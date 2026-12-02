package app

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Nwflower/reims-go/internal/config"
	"github.com/Nwflower/reims-go/internal/guesttools"
	"github.com/Nwflower/reims-go/internal/i18n"
	"github.com/Nwflower/reims-go/internal/plugin"
	"github.com/Nwflower/reims-go/internal/plugin/builtin"
)

// Switching the Guest Tools plugin off must stop the bridge for real: feature
// calls get an error instead of quietly starting a new server.
func TestGuestToolsBridgeFollowsPluginSwitch(t *testing.T) {
	dataRoot := t.TempDir()
	mgr, err := plugin.NewManager(plugin.ManagerOptions{DataRoot: dataRoot, HostVersion: "0.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	cfg := config.Default()
	cfg.DataRoot = dataRoot
	cfg.Locale = i18n.EnUS
	a := &App{cfg: cfg, pluginMgr: mgr}

	err = mgr.Registry().Register(plugin.PluginDef{
		Manifest: plugin.Manifest{Schema: 1, ID: builtin.IDGuestTools, Version: "0.0.0"},
		Source:   plugin.SourceBuiltin,
		Trust:    plugin.TrustOfficial,
		Desired:  false,
		Activate: func(_ context.Context, sc *plugin.Scope) error {
			srv := guesttools.NewTransportServer(nil)
			if _, err := srv.Start(-1); err != nil {
				return err
			}
			sc.Provide(builtin.ServiceGuestToolsTransport, "1.0.0", srv)
			sc.OnDispose(func() {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				_ = srv.Close(ctx)
			})
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr.Registry().Reconcile(context.Background())

	if _, _, err := a.ensureGuestToolsBridge(); err == nil || !strings.Contains(err.Error(), "turned off") {
		t.Fatalf("plugin off: want a turned-off error, got %v", err)
	}
	if a.guestTools != nil {
		t.Fatal("plugin off: a feature call started the Guest Tools server")
	}

	if err := mgr.Registry().SetDesired(context.Background(), builtin.IDGuestTools, true); err != nil {
		t.Fatal(err)
	}
	srv, port, err := a.ensureGuestToolsBridge()
	if err != nil || srv == nil || port <= 0 {
		t.Fatalf("plugin on: want the plugin's server, got srv=%v port=%d err=%v", srv, port, err)
	}

	if err := mgr.Registry().SetDesired(context.Background(), builtin.IDGuestTools, false); err != nil {
		t.Fatal(err)
	}
	if a.guestToolsEnabled() {
		t.Fatal("plugin switched back off: Guest Tools still reported as available")
	}
}

type stubFileClip struct {
	files []string
	seq   uint32
}

func (c *stubFileClip) ReadText() (string, error)   { return "", nil }
func (c *stubFileClip) WriteText(string) error      { c.seq++; return nil }
func (c *stubFileClip) WritePNG([]byte) error       { c.seq++; return nil }
func (c *stubFileClip) SequenceNumber() uint32      { return c.seq }
func (c *stubFileClip) WriteFiles(p []string) error { c.files = p; c.seq++; return nil }
func (c *stubFileClip) Read() (guesttools.ClipPayload, error) {
	if len(c.files) > 0 {
		return guesttools.ClipPayload{Kind: guesttools.ClipFiles, Files: c.files}, nil
	}
	return guesttools.ClipPayload{}, nil
}

// Completing first-run setup without restarting must bind the clipboard file
// staging directory on the existing Server so guest-to-host file uploads do not
// fail with 503.
func TestGuestToolsServerConfiguresClipStagingAfterSetup(t *testing.T) {
	suggestedDir := t.TempDir()
	chosenDir := t.TempDir()
	cfg := config.Default()
	cfg.DataRoot = suggestedDir
	clip := &stubFileClip{seq: 1}
	srv := guesttools.NewServer(clip)
	a := &App{cfg: cfg, needsSetup: true, guestTools: srv}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Close(ctx)
	}()

	_, port, _, err := a.startGuestToolsServer()
	if err != nil {
		t.Fatal(err)
	}
	tok := "tok-setup-transition-000000000000000"
	srv.RegisterVM(guesttools.VMConfig{VMName: "mac", Token: tok})

	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	content := []byte("after-setup")
	if err := tw.WriteHeader(&tar.Header{Name: "doc.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	_, _ = tw.Write(content)
	_ = tw.Close()

	postTar := func() int {
		req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/v1/clipboard", port), bytes.NewReader(tarBuf.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/x-tar")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	if code := postTar(); code != http.StatusServiceUnavailable {
		t.Fatalf("before setup completion: got %d, want 503", code)
	}
	if entries := dirEntries(t, suggestedDir); len(entries) != 0 {
		t.Fatalf("suggested folder written before setup: %v", entries)
	}

	// Simulate finishing first-run setup onto chosenDir without restarting.
	a.mu.Lock()
	a.cfg.DataRoot = chosenDir
	a.needsSetup = false
	a.root.ReadOnly = false
	a.mu.Unlock()
	if _, _, _, err := a.startGuestToolsServer(); err != nil {
		t.Fatal(err)
	}

	if code := postTar(); code != http.StatusOK {
		t.Fatalf("after setup completion without restart: got %d, want 200", code)
	}
	if len(clip.files) != 1 {
		t.Fatalf("expected 1 unpacked clipboard file, got %v", clip.files)
	}
	if got, err := os.ReadFile(clip.files[0]); err != nil || string(got) != "after-setup" {
		t.Fatalf("unpacked file content = %q, err=%v", got, err)
	}
	if !strings.HasPrefix(clip.files[0], filepath.Join(chosenDir, "tmp", "clip-files")) {
		t.Fatalf("unpacked file path %q outside chosen DataRoot", clip.files[0])
	}
}
