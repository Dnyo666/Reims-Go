package guesttools

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHDropEncodeDecodeRoundTrip(t *testing.T) {
	want := []string{
		filepath.Clean(`C:\Users\Alice\Documents\报告 2026.pdf`),
		filepath.Clean(`D:\Media\Project Folder`),
	}
	raw, err := encodeHDropBytes(want)
	if err != nil {
		t.Fatalf("encodeHDropBytes: %v", err)
	}
	got, err := parseHDropBytes(raw)
	if err != nil {
		t.Fatalf("parseHDropBytes: %v", err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// ANSI (fWide=0) compatibility fallback.
	ansi := make([]byte, dropFilesHeaderSize)
	binary.LittleEndian.PutUint32(ansi[0:4], dropFilesHeaderSize)
	binary.LittleEndian.PutUint32(ansi[16:20], 0)
	ansi = append(ansi, []byte("C:\\temp\\one.txt\x00D:\\two.bin\x00\x00")...)
	ansiPaths, err := parseHDropBytes(ansi)
	if err != nil {
		t.Fatalf("parseHDropBytes ANSI: %v", err)
	}
	wantANSI := []string{filepath.Clean(`C:\temp\one.txt`), filepath.Clean(`D:\two.bin`)}
	if !slices.Equal(ansiPaths, wantANSI) {
		t.Fatalf("ANSI got %v, want %v", ansiPaths, wantANSI)
	}

	if _, err := encodeHDropBytes(nil); err == nil {
		t.Fatal("expected error on empty path list")
	}
	if _, err := encodeHDropBytes([]string{"bad\x00path"}); err == nil {
		t.Fatal("expected error on NUL byte in path")
	}
	if _, err := parseHDropBytes([]byte("short")); err == nil {
		t.Fatal("expected error on short buffer")
	}
}

type tarTestEntry struct {
	name     string
	typeflag byte
	body     string
	linkname string
}

func buildTestTar(t *testing.T, entries []tarTestEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		tf := e.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		hdr := &tar.Header{
			Name:     e.name,
			Typeflag: tf,
			Mode:     0o644,
			Linkname: e.linkname,
		}
		if tf == tar.TypeDir {
			hdr.Mode = 0o755
		} else if tf == tar.TypeXGlobalHeader {
			hdr.Mode = 0
			hdr.PAXRecords = map[string]string{"comment": "macos-pax"}
		} else if tf == tar.TypeReg {
			hdr.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if tf == tar.TypeReg && len(e.body) > 0 {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestClipboardHostToGuestVirtualWebDAVAndIsolation(t *testing.T) {
	tmp := t.TempDir()
	hostDir := filepath.Join(tmp, "host-src")
	subDir := filepath.Join(hostDir, "bundle")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	selectedFile := filepath.Join(hostDir, "video.mp4")
	siblingSecret := filepath.Join(hostDir, "secret-sibling.txt")
	nestedFile := filepath.Join(subDir, "readme.md")
	if err := os.WriteFile(selectedFile, []byte("large-video-stream"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(siblingSecret, []byte("DO-NOT-EXPOSE"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nestedFile, []byte("# Nested Doc"), 0o644); err != nil {
		t.Fatal(err)
	}

	clip := &memClipboard{}
	if err := clip.WriteFiles([]string{selectedFile, subDir}); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(clip)
	srv.SetClipStagingDir(filepath.Join(tmp, "staging"))
	port, err := srv.Start(-1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close(context.Background()) }()

	srv.RegisterVM(VMConfig{VMName: "mac1", Token: "tok-mac1-0000000000000000000000000000"})
	srv.RegisterVM(VMConfig{VMName: "mac2", Token: "tok-mac2-0000000000000000000000000000"})
	baseURL := "http://127.0.0.1:" + strconvItoa(port)

	doAuth := func(token, method, path string) *http.Response {
		req, err := http.NewRequest(method, baseURL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// Legacy guest without accept=files must NOT receive JSON manifest.
	legacyResp := doAuth("tok-mac1-0000000000000000000000000000", http.MethodGet, "/v1/clipboard?accept=image")
	_ = legacyResp.Body.Close()
	if legacyResp.StatusCode != http.StatusNotModified {
		t.Fatalf("legacy client without accept=files got %d, want 304", legacyResp.StatusCode)
	}

	// Upgraded guest with accept=image,files receives lightweight JSON batch manifest.
	resp := doAuth("tok-mac1-0000000000000000000000000000", http.MethodGet, "/v1/clipboard?accept=image,files")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Clip-Kind") != string(ClipFiles) {
		t.Fatalf("GET files clipboard = %d kind=%q", resp.StatusCode, resp.Header.Get("X-Clip-Kind"))
	}
	clipHash := resp.Header.Get("X-Clip-Hash")
	var mf clipBatchManifest
	if err := json.NewDecoder(resp.Body).Decode(&mf); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if !strings.HasPrefix(mf.Batch, "b_") || !slices.Equal(mf.Items, []string{"video.mp4", "bundle"}) {
		t.Fatalf("unexpected manifest: %+v", mf)
	}

	// Subsequent poll with matching since=hash returns 304 without creating new batches.
	unchanged := doAuth("tok-mac1-0000000000000000000000000000", http.MethodGet, "/v1/clipboard?accept=image,files&since="+clipHash)
	_ = unchanged.Body.Close()
	if unchanged.StatusCode != http.StatusNotModified {
		t.Fatalf("unchanged poll got %d, want 304", unchanged.StatusCode)
	}

	// Read explicitly selected file and nested file over /dav-clip/mac1/<batch>/.
	rFile := doAuth("tok-mac1-0000000000000000000000000000", http.MethodGet, "/dav-clip/mac1/"+mf.Batch+"/video.mp4")
	fileBody, _ := io.ReadAll(rFile.Body)
	_ = rFile.Body.Close()
	if rFile.StatusCode != http.StatusOK || string(fileBody) != "large-video-stream" {
		t.Fatalf("read selected file = %d %q", rFile.StatusCode, fileBody)
	}

	rNested := doAuth("tok-mac1-0000000000000000000000000000", http.MethodGet, "/dav-clip/mac1/"+mf.Batch+"/bundle/readme.md")
	nestedBody, _ := io.ReadAll(rNested.Body)
	_ = rNested.Body.Close()
	if rNested.StatusCode != http.StatusOK || string(nestedBody) != "# Nested Doc" {
		t.Fatalf("read nested file = %d %q", rNested.StatusCode, nestedBody)
	}

	// Unselected sibling in the same parent folder must NEVER be reachable.
	rSibling := doAuth("tok-mac1-0000000000000000000000000000", http.MethodGet, "/dav-clip/mac1/"+mf.Batch+"/secret-sibling.txt")
	_ = rSibling.Body.Close()
	if rSibling.StatusCode != http.StatusNotFound {
		t.Fatalf("sibling file status = %d, want 404", rSibling.StatusCode)
	}

	// Cross-VM isolation: mac2 cannot read mac1's route or batch.
	rWrongVM := doAuth("tok-mac2-0000000000000000000000000000", http.MethodGet, "/dav-clip/mac1/"+mf.Batch+"/video.mp4")
	_ = rWrongVM.Body.Close()
	if rWrongVM.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-VM route status = %d, want 403", rWrongVM.StatusCode)
	}
	rOtherBatch := doAuth("tok-mac2-0000000000000000000000000000", http.MethodGet, "/dav-clip/mac2/"+mf.Batch+"/video.mp4")
	_ = rOtherBatch.Body.Close()
	if rOtherBatch.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-VM batch status = %d, want 404", rOtherBatch.StatusCode)
	}

	// All WebDAV write methods must be rejected.
	for _, method := range []string{http.MethodPut, http.MethodDelete, "MKCOL", "MOVE", "COPY", "LOCK"} {
		wResp := doAuth("tok-mac1-0000000000000000000000000000", method, "/dav-clip/mac1/"+mf.Batch+"/video.mp4")
		_ = wResp.Body.Close()
		if wResp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("write method %s status = %d, want 405", method, wResp.StatusCode)
		}
	}

	// Rolling retention keeps the latest 3 batches and evicts the oldest (4th).
	batches := []string{mf.Batch}
	for i := 0; i < 3; i++ {
		f := filepath.Join(hostDir, "extra-"+strconvItoa(i)+".txt")
		if err := os.WriteFile(f, []byte("extra"), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = clip.WriteFiles([]string{f})
		bResp := doAuth("tok-mac1-0000000000000000000000000000", http.MethodGet, "/v1/clipboard?accept=files")
		var bMf clipBatchManifest
		_ = json.NewDecoder(bResp.Body).Decode(&bMf)
		_ = bResp.Body.Close()
		batches = append(batches, bMf.Batch)
	}
	evicted := doAuth("tok-mac1-0000000000000000000000000000", http.MethodGet, "/dav-clip/mac1/"+batches[0]+"/video.mp4")
	_ = evicted.Body.Close()
	if evicted.StatusCode != http.StatusNotFound {
		t.Fatalf("oldest batch after 4 copies status = %d, want 404", evicted.StatusCode)
	}
	kept := doAuth("tok-mac1-0000000000000000000000000000", http.MethodGet, "/dav-clip/mac1/"+batches[1]+"/extra-0.txt")
	_ = kept.Body.Close()
	if kept.StatusCode != http.StatusOK {
		t.Fatalf("3rd most recent batch status = %d, want 200", kept.StatusCode)
	}
}

func TestClipboardHostToGuestTarFallbackAndLimit(t *testing.T) {
	tmp := t.TempDir()
	smallFile := filepath.Join(tmp, "note.txt")
	largeFile := filepath.Join(tmp, "big.bin")
	if err := os.WriteFile(smallFile, []byte("fallback-ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(largeFile, bytes.Repeat([]byte("X"), 4096), 0o644); err != nil {
		t.Fatal(err)
	}

	clip := &memClipboard{}
	srv := NewServer(clip)
	srv.RegisterVM(VMConfig{VMName: "mac", Token: "tok-fallback-0000000000000000000000"})
	pol := DefaultClipboardPolicy()
	pol.MaxFileBytes = 1024
	srv.SetGlobalClipboardPolicy(pol)

	// Small file fits within MaxFileBytes -> tar fallback succeeds.
	_ = clip.WriteFiles([]string{smallFile})
	mfRec := clipboardRequest(t, srv, http.MethodGet, "?accept=files", "", "", nil)
	// Authenticate with the registered token via custom helper.
	doGet := func(query string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v1/clipboard"+query, nil)
		req.Header.Set("Authorization", "Bearer tok-fallback-0000000000000000000000")
		rec := httptest.NewRecorder()
		srv.handleClipboard(rec, req)
		return rec
	}
	_ = mfRec
	resSmall := doGet("?accept=files")
	var mfSmall clipBatchManifest
	if err := json.Unmarshal(resSmall.Body.Bytes(), &mfSmall); err != nil {
		t.Fatal(err)
	}
	if mfSmall.ExceedsTarLimit {
		t.Fatalf("expected small batch within tar limit: %+v", mfSmall)
	}
	tarSmall := doGet("?batch=" + mfSmall.Batch + "&format=tar")
	if tarSmall.Code != http.StatusOK {
		t.Fatalf("small tar fallback status = %d", tarSmall.Code)
	}
	tr := tar.NewReader(bytes.NewReader(tarSmall.Body.Bytes()))
	hdr, err := tr.Next()
	if err != nil || hdr.Name != "note.txt" {
		t.Fatalf("tar entry = %+v, err=%v", hdr, err)
	}

	// Large file exceeds MaxFileBytes -> WebDAV manifest still works, tar fallback returns 413.
	_ = clip.WriteFiles([]string{largeFile})
	resLarge := doGet("?accept=files")
	var mfLarge clipBatchManifest
	if err := json.Unmarshal(resLarge.Body.Bytes(), &mfLarge); err != nil {
		t.Fatal(err)
	}
	if !mfLarge.ExceedsTarLimit {
		t.Fatalf("expected ExceedsTarLimit=true for 4096B > 1024B: %+v", mfLarge)
	}
	tarLarge := doGet("?batch=" + mfLarge.Batch + "&format=tar")
	if tarLarge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("large tar fallback status = %d, want 413", tarLarge.Code)
	}
}

func TestClipboardGuestToHostTarUploadSecurityAndCleanup(t *testing.T) {
	tmp := t.TempDir()
	staging := filepath.Join(tmp, "tmp", "clip-files")
	clip := &memClipboard{seq: 5}
	srv := newClipboardTestServer(clip)
	srv.SetClipStagingDir(staging)

	// Valid multi-entry archive unpacks into staging, writes ClipFiles, and suppresses echo.
	validTar := buildTestTar(t, []tarTestEntry{
		{name: "pax_global_header", typeflag: tar.TypeXGlobalHeader},
		{name: "./hello.txt", body: "from-macos"},
		{name: "folder/", typeflag: tar.TypeDir},
		{name: "folder/.DS_Store", body: "ignored"},
		{name: "folder/._appledouble", body: "ignored"},
		{name: "folder/sub.txt", body: "nested"},
		{name: "note 14:30.md", body: "colon-ok"},
		{name: "note 14?30.md", body: "dedup-ok"},
	})
	post := clipboardRequest(t, srv, http.MethodPost, "", "application/x-tar", "5", validTar)
	if post.Code != http.StatusOK || post.Header().Get("X-Clip-Kind") != string(ClipFiles) {
		t.Fatalf("valid tar POST = %d %v %q", post.Code, post.Header(), post.Body.String())
	}
	postHash := post.Header().Get("X-Clip-Hash")
	if postHash == "" || post.Header().Get("X-Clip-Seq") != "6" {
		t.Fatalf("unexpected POST headers: %v", post.Header())
	}
	gotClip, _ := clip.Read()
	if gotClip.Kind != ClipFiles || len(gotClip.Files) != 4 {
		t.Fatalf("host clipboard after tar POST = %+v", gotClip)
	}
	if data, err := os.ReadFile(gotClip.Files[0]); err != nil || string(data) != "from-macos" {
		t.Fatalf("unpacked hello.txt = %q, err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(gotClip.Files[1], ".DS_Store")); !os.IsNotExist(err) {
		t.Fatal(".DS_Store should be stripped on host unpack")
	}
	if filepath.Base(gotClip.Files[2]) != "note 14_30.md" || filepath.Base(gotClip.Files[3]) != "note 14_30 (2).md" {
		t.Fatalf("unexpected sanitized/deduped names: %q, %q", gotClip.Files[2], gotClip.Files[3])
	}

	// Echo prevention: polling with X-Clip-Hash returned by POST yields 304 Not Modified.
	echoPoll := clipboardRequest(t, srv, http.MethodGet, "?accept=image,files&since="+postHash, "", "", nil)
	if echoPoll.Code != http.StatusNotModified {
		t.Fatalf("echo poll after guest upload = %d, want 304", echoPoll.Code)
	}

	// Reject malicious archives (traversal, absolute path, symlink, hardlink, reserved names).
	for _, bad := range []struct {
		name  string
		entry tarTestEntry
	}{
		{"parent traversal", tarTestEntry{name: "../escape.txt", body: "bad"}},
		{"nested traversal", tarTestEntry{name: "dir/../../escape.txt", body: "bad"}},
		{"absolute path", tarTestEntry{name: "/etc/passwd", body: "bad"}},
		{"backslash path", tarTestEntry{name: `dir\escape.txt`, body: "bad"}},
		{"windows reserved device", tarTestEntry{name: "CON.txt", body: "bad"}},
		{"symlink entry", tarTestEntry{name: "link", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"}},
		{"hardlink entry", tarTestEntry{name: "hlink", typeflag: tar.TypeLink, linkname: "hello.txt"}},
	} {
		t.Run(bad.name, func(t *testing.T) {
			badTar := buildTestTar(t, []tarTestEntry{bad.entry})
			res := clipboardRequest(t, srv, http.MethodPost, "", "application/x-tar", "", badTar)
			if res.Code != http.StatusBadRequest {
				t.Fatalf("%s: got %d (%s), want 400", bad.name, res.Code, res.Body.String())
			}
		})
	}

	// Reject oversized payload with 413.
	pol := DefaultClipboardPolicy()
	pol.MaxFileBytes = 32
	srv.SetGlobalClipboardPolicy(pol)
	bigTar := buildTestTar(t, []tarTestEntry{{name: "big.bin", body: strings.Repeat("A", 128)}})
	over := clipboardRequest(t, srv, http.MethodPost, "", "application/x-tar", "", bigTar)
	if over.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized tar = %d, want 413", over.Code)
	}

	// Disabling clipboard plugin wipes staging directory completely (zero residue).
	srv.SetClipboardActive(false)
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Fatalf("expected staging dir %s removed on disable, stat err=%v", staging, err)
	}
}

func TestPruneExpiredClipStagingPreservesActiveClipboardBatch(t *testing.T) {
	staging := filepath.Join(t.TempDir(), "tmp", "clip-files")
	clip := &memClipboard{seq: 1}
	srv := newClipboardTestServer(clip)
	srv.SetClipStagingDir(staging)

	tarData := buildTestTar(t, []tarTestEntry{{name: "keep-me.txt", body: "still-on-clipboard"}})
	post := clipboardRequest(t, srv, http.MethodPost, "", "application/x-tar", "", tarData)
	if post.Code != http.StatusOK {
		t.Fatalf("tar POST = %d: %s", post.Code, post.Body.String())
	}
	cur, _ := clip.Read()
	if cur.Kind != ClipFiles || len(cur.Files) != 1 {
		t.Fatalf("clipboard = %+v", cur)
	}
	activeFile := cur.Files[0]

	// Even past clipStagingMaxAge, pruning must keep the batch while it backs CF_HDROP.
	future := time.Now().Add(clipStagingMaxAge + 5*time.Minute)
	srv.pruneExpiredClipStaging(future)
	if data, err := os.ReadFile(activeFile); err != nil || string(data) != "still-on-clipboard" {
		t.Fatalf("active clipboard file removed prematurely: %q, err=%v", data, err)
	}

	// Once the user copies something else, the expired batch is reclaimed cleanly.
	_ = clip.WriteText("replaced")
	srv.pruneExpiredClipStaging(future)
	if _, err := os.Stat(filepath.Dir(activeFile)); !os.IsNotExist(err) {
		t.Fatalf("expected expired inactive batch directory removed, stat err=%v", err)
	}
}
