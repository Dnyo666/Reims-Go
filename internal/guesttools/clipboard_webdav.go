package guesttools

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/net/webdav"
)

type clipDAVEntry struct {
	prefix  string
	token   string
	handler *webdav.Handler
}

// --- Read-only virtual WebDAV at /dav-clip/<vmName>/ ---

func (s *Server) handleClipWebDAV(w http.ResponseWriter, r *http.Request) {
	vm := s.authenticate(r)
	if vm == nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="ReimsClipboard"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !s.EffectiveClipboardPolicy(vm.key).Enabled {
		writeFeatureDisabled(w, "clipboard")
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/dav-clip/")
	vmPart, _, _ := strings.Cut(trimmed, "/")
	if vmPart != vm.name {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !allowPROPFINDDepth(w, r) {
		return
	}
	if !allowReadOnlyDAV(w, r) {
		return
	}
	handler, err := s.getOrCreateClipDAVHandler(vm)
	if err != nil {
		http.Error(w, "clipboard share unavailable", http.StatusNotFound)
		return
	}
	handler.ServeHTTP(w, r)
}

func (s *Server) getOrCreateClipDAVHandler(vm *registeredVM) (*webdav.Handler, error) {
	prefix := "/dav-clip/" + vm.name
	s.mu.Lock()
	defer s.mu.Unlock()
	live := s.vms[vm.key]
	if live == nil || live.token != vm.token || !s.clipboardActive {
		return nil, os.ErrPermission
	}
	if s.clipDAVHandlers == nil {
		s.clipDAVHandlers = make(map[string]*clipDAVEntry)
	}
	if entry, ok := s.clipDAVHandlers[vm.key]; ok && entry.prefix == prefix && entry.token == vm.token {
		return entry.handler, nil
	}
	fsys := &clipWebDAVFS{
		srv:     s,
		vmKey:   vm.key,
		vmToken: vm.token,
	}
	handler := &webdav.Handler{
		Prefix:     prefix,
		FileSystem: fsys,
		LockSystem: webdav.NewMemLS(),
	}
	s.clipDAVHandlers[vm.key] = &clipDAVEntry{
		prefix:  prefix,
		token:   vm.token,
		handler: handler,
	}
	return handler, nil
}

type clipWebDAVFS struct {
	srv     *Server
	vmKey   string
	vmToken string
}

func (f *clipWebDAVFS) verifyAccess() error {
	f.srv.mu.RLock()
	defer f.srv.mu.RUnlock()
	if !f.srv.clipboardActive {
		return os.ErrPermission
	}
	live := f.srv.vms[f.vmKey]
	if live == nil || live.token != f.vmToken {
		return os.ErrPermission
	}
	return nil
}

func (f *clipWebDAVFS) Mkdir(_ context.Context, _ string, _ os.FileMode) error {
	return os.ErrPermission
}

func (f *clipWebDAVFS) RemoveAll(_ context.Context, _ string) error {
	return os.ErrPermission
}

func (f *clipWebDAVFS) Rename(_ context.Context, _, _ string) error {
	return os.ErrPermission
}

func statClipBatchItem(item clipBatchItem) (fs.FileInfo, error) {
	if !item.isDir {
		parentRoot, err := os.OpenRoot(item.parentDir)
		if err != nil {
			return nil, err
		}
		defer parentRoot.Close()
		info, err := statDAVEntry(parentRoot, item.baseName)
		if err != nil {
			return nil, err
		}
		if info.IsDir() || !isSharedRegularFile(info.Mode()) {
			return nil, os.ErrPermission
		}
		return renamedFileInfo{FileInfo: info, name: item.name}, nil
	}
	dirRoot, err := openSharedRoot(item.dirRoot, false)
	if err != nil {
		return nil, err
	}
	defer dirRoot.Close()
	info, err := statDAVEntry(dirRoot, ".")
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, os.ErrPermission
	}
	return renamedFileInfo{FileInfo: info, name: item.name}, nil
}

func (f *clipWebDAVFS) Stat(_ context.Context, name string) (os.FileInfo, error) {
	if err := f.verifyAccess(); err != nil {
		return nil, err
	}
	rel, err := davRelativePath(name)
	if err != nil {
		return nil, err
	}
	if rel == "." {
		return virtualDirInfo{name: "/", modTime: time.Now()}, nil
	}
	batchID, rest, hasRest := strings.Cut(rel, "/")
	batch := f.srv.lookupClipHostBatch(f.vmKey, batchID)
	if batch == nil {
		return nil, os.ErrNotExist
	}
	if !hasRest {
		return virtualDirInfo{name: batchID, modTime: batch.createdAt}, nil
	}
	entryName, subPath, hasSub := strings.Cut(rest, "/")
	item, ok := batch.items[entryName]
	if !ok {
		return nil, os.ErrNotExist
	}
	if !item.isDir {
		if hasSub {
			return nil, os.ErrNotExist
		}
		return statClipBatchItem(item)
	}
	if !hasSub {
		return statClipBatchItem(item)
	}
	dirRoot, err := openSharedRoot(item.dirRoot, false)
	if err != nil {
		return nil, err
	}
	defer dirRoot.Close()
	if err := checkSharedFileParents(dirRoot, subPath); err != nil {
		return nil, os.ErrPermission
	}
	return statDAVEntry(dirRoot, subPath)
}

func (f *clipWebDAVFS) OpenFile(_ context.Context, name string, flag int, _ os.FileMode) (webdav.File, error) {
	const writeFlags = os.O_WRONLY | os.O_RDWR | os.O_APPEND | os.O_CREATE | os.O_EXCL | os.O_TRUNC
	if flag&writeFlags != 0 {
		return nil, os.ErrPermission
	}
	if err := f.verifyAccess(); err != nil {
		return nil, err
	}
	rel, err := davRelativePath(name)
	if err != nil {
		return nil, err
	}
	if rel == "." {
		batches := f.srv.listClipHostBatches(f.vmKey)
		entries := make([]fs.FileInfo, 0, len(batches))
		var latest time.Time
		for _, b := range batches {
			entries = append(entries, virtualDirInfo{name: b.id, modTime: b.createdAt})
			if b.createdAt.After(latest) {
				latest = b.createdAt
			}
		}
		if latest.IsZero() {
			latest = time.Now()
		}
		return &virtualDirFile{
			info:    virtualDirInfo{name: "/", modTime: latest},
			entries: entries,
		}, nil
	}

	batchID, rest, hasRest := strings.Cut(rel, "/")
	batch := f.srv.lookupClipHostBatch(f.vmKey, batchID)
	if batch == nil {
		return nil, os.ErrNotExist
	}
	if !hasRest {
		entries := make([]fs.FileInfo, 0, len(batch.order))
		for _, entryName := range batch.order {
			it := batch.items[entryName]
			if info, err := statClipBatchItem(it); err == nil {
				entries = append(entries, info)
			}
		}
		return &virtualDirFile{
			info:    virtualDirInfo{name: batchID, modTime: batch.createdAt},
			entries: entries,
		}, nil
	}

	entryName, subPath, hasSub := strings.Cut(rest, "/")
	item, ok := batch.items[entryName]
	if !ok {
		return nil, os.ErrNotExist
	}
	if !item.isDir {
		if hasSub {
			return nil, os.ErrNotExist
		}
		parentRoot, err := os.OpenRoot(item.parentDir)
		if err != nil {
			return nil, err
		}
		defer parentRoot.Close()
		info, err := statDAVEntry(parentRoot, item.baseName)
		if err != nil {
			return nil, err
		}
		if info.IsDir() || !isSharedRegularFile(info.Mode()) {
			return nil, os.ErrPermission
		}
		file, err := parentRoot.OpenFile(item.baseName, os.O_RDONLY, 0)
		if err != nil {
			return nil, err
		}
		return &readOnlyClipFile{File: file, overrideName: item.name}, nil
	}

	dirRoot, err := openSharedRoot(item.dirRoot, false)
	if err != nil {
		return nil, err
	}
	targetRel := "."
	overrideName := item.name
	if hasSub {
		if err := checkSharedFileParents(dirRoot, subPath); err != nil {
			_ = dirRoot.Close()
			return nil, os.ErrPermission
		}
		targetRel = subPath
		overrideName = ""
	}
	info, err := statDAVEntry(dirRoot, targetRel)
	if err != nil {
		_ = dirRoot.Close()
		return nil, err
	}
	file, err := dirRoot.OpenFile(targetRel, os.O_RDONLY, 0)
	if err != nil {
		_ = dirRoot.Close()
		return nil, err
	}
	if !info.IsDir() {
		_ = dirRoot.Close()
		return &readOnlyClipFile{File: file}, nil
	}
	// Keep dirRoot open on directory handles so Readdir can Lstat children safely.
	return &readOnlyClipDirFile{
		File:         file,
		dirRoot:      dirRoot,
		dirRel:       targetRel,
		overrideName: overrideName,
	}, nil
}

type virtualDirInfo struct {
	name    string
	modTime time.Time
}

func (d virtualDirInfo) Name() string       { return d.name }
func (d virtualDirInfo) Size() int64        { return 0 }
func (d virtualDirInfo) Mode() fs.FileMode  { return fs.ModeDir | 0o555 }
func (d virtualDirInfo) ModTime() time.Time { return d.modTime }
func (d virtualDirInfo) IsDir() bool        { return true }
func (d virtualDirInfo) Sys() any           { return nil }

type renamedFileInfo struct {
	fs.FileInfo
	name string
}

func (r renamedFileInfo) Name() string {
	if r.name != "" {
		return r.name
	}
	return r.FileInfo.Name()
}

type virtualDirFile struct {
	info    fs.FileInfo
	entries []fs.FileInfo
	pos     int
}

func (d *virtualDirFile) Close() error                       { return nil }
func (d *virtualDirFile) Read([]byte) (int, error)           { return 0, io.EOF }
func (d *virtualDirFile) Write([]byte) (int, error)          { return 0, os.ErrPermission }
func (d *virtualDirFile) Stat() (fs.FileInfo, error)         { return d.info, nil }
func (d *virtualDirFile) Seek(offset int64, whence int) (int64, error) {
	if offset == 0 && whence == io.SeekStart {
		d.pos = 0
		return 0, nil
	}
	return 0, os.ErrInvalid
}

func (d *virtualDirFile) Readdir(count int) ([]fs.FileInfo, error) {
	if count <= 0 {
		out := append([]fs.FileInfo(nil), d.entries[d.pos:]...)
		d.pos = len(d.entries)
		return out, nil
	}
	if d.pos >= len(d.entries) {
		return nil, io.EOF
	}
	end := min(d.pos+count, len(d.entries))
	out := append([]fs.FileInfo(nil), d.entries[d.pos:end]...)
	d.pos = end
	return out, nil
}

type readOnlyClipFile struct {
	*os.File
	overrideName string
}

func (f *readOnlyClipFile) Write([]byte) (int, error) { return 0, os.ErrPermission }

func (f *readOnlyClipFile) Stat() (fs.FileInfo, error) {
	info, err := f.File.Stat()
	if err != nil || f.overrideName == "" {
		return info, err
	}
	return renamedFileInfo{FileInfo: info, name: f.overrideName}, nil
}

type readOnlyClipDirFile struct {
	*os.File
	dirRoot      *os.Root
	dirRel       string
	overrideName string
	filtered     []fs.FileInfo
	loaded       bool
	pos          int
}

func (f *readOnlyClipDirFile) Write([]byte) (int, error) { return 0, os.ErrPermission }

func (f *readOnlyClipDirFile) Close() error {
	err1 := f.File.Close()
	var err2 error
	if f.dirRoot != nil {
		err2 = f.dirRoot.Close()
		f.dirRoot = nil
	}
	return errors.Join(err1, err2)
}

func (f *readOnlyClipDirFile) Stat() (fs.FileInfo, error) {
	info, err := f.File.Stat()
	if err != nil || f.overrideName == "" {
		return info, err
	}
	return renamedFileInfo{FileInfo: info, name: f.overrideName}, nil
}

func (f *readOnlyClipDirFile) Readdir(count int) ([]fs.FileInfo, error) {
	if !f.loaded {
		raw, err := f.File.Readdir(-1)
		if err != nil {
			return nil, err
		}
		f.loaded = true
		f.filtered = make([]fs.FileInfo, 0, len(raw))
		for _, child := range raw {
			name := child.Name()
			if name == "" || name == "." || name == ".." {
				continue
			}
			childRel := name
			if f.dirRel != "." {
				childRel = f.dirRel + "/" + name
			}
			checked, err := statDAVEntry(f.dirRoot, childRel)
			if err != nil {
				continue
			}
			if !checked.IsDir() && !isSharedRegularFile(checked.Mode()) {
				continue
			}
			f.filtered = append(f.filtered, checked)
		}
	}
	if count <= 0 {
		out := append([]fs.FileInfo(nil), f.filtered[f.pos:]...)
		f.pos = len(f.filtered)
		return out, nil
	}
	if f.pos >= len(f.filtered) {
		return nil, io.EOF
	}
	end := min(f.pos+count, len(f.filtered))
	out := append([]fs.FileInfo(nil), f.filtered[f.pos:end]...)
	f.pos = end
	return out, nil
}

// --- Host-to-Guest HTTP tar fallback when WebDAV mount is unavailable ---

func (s *Server) serveClipboardBatchTar(w http.ResponseWriter, _ *http.Request, vmKey, batchID string) {
	policy := s.EffectiveClipboardPolicy(vmKey)
	if !policy.Enabled {
		writeFeatureDisabled(w, "clipboard")
		return
	}
	if !policy.SyncFiles || policy.Direction == ClipboardGuestToHost {
		http.Error(w, "file clipboard disabled", http.StatusForbidden)
		return
	}
	batch := s.lookupClipHostBatch(vmKey, batchID)
	if batch == nil {
		http.Error(w, "clipboard batch not found", http.StatusNotFound)
		return
	}
	maxBytes := int64(policy.MaxFileBytes)
	if batch.scannedLimit == maxBytes && batch.exceedsTarLimit {
		http.Error(w, "clipboard files exceed fallback size limit", http.StatusRequestEntityTooLarge)
		return
	}
	if total, exceeds := measureClipBatchBytes(orderedBatchItems(batch), maxBytes); exceeds || total > maxBytes {
		http.Error(w, "clipboard files exceed fallback size limit", http.StatusRequestEntityTooLarge)
		return
	}

	s.touchLastSeen(vmKey)
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("X-Clip-Batch", batch.id)
	tw := tar.NewWriter(w)
	defer func() { _ = tw.Close() }()

	var writtenBytes int64
	var fileCount int
	for _, entryName := range batch.order {
		item := batch.items[entryName]
		if err := writeClipItemToTar(tw, item, maxBytes, &writtenBytes, &fileCount); err != nil {
			atomic.AddUint64(&s.clipStatsErr, 1)
			return
		}
	}
}

func orderedBatchItems(b *clipHostBatch) []clipBatchItem {
	out := make([]clipBatchItem, 0, len(b.order))
	for _, name := range b.order {
		out = append(out, b.items[name])
	}
	return out
}

func writeClipItemToTar(tw *tar.Writer, item clipBatchItem, maxBytes int64, writtenBytes *int64, fileCount *int) error {
	if !item.isDir {
		*fileCount++
		if *fileCount > MaxClipboardFileCount {
			return errClipArchiveTooLarge
		}
		parentRoot, err := os.OpenRoot(item.parentDir)
		if err != nil {
			return err
		}
		defer parentRoot.Close()
		info, err := statDAVEntry(parentRoot, item.baseName)
		if err != nil {
			return err
		}
		if !isSharedRegularFile(info.Mode()) {
			return os.ErrPermission
		}
		if *writtenBytes+info.Size() > maxBytes {
			return errClipArchiveTooLarge
		}
		f, err := parentRoot.OpenFile(item.baseName, os.O_RDONLY, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		hdr := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     item.name,
			Size:     info.Size(),
			Mode:     0o644,
			ModTime:  info.ModTime(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		n, err := io.CopyN(tw, f, info.Size())
		*writtenBytes += n
		return err
	}

	dirRoot, err := openSharedRoot(item.dirRoot, false)
	if err != nil {
		return err
	}
	defer dirRoot.Close()

	return fs.WalkDir(dirRoot.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if rel != "." && d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if rel != "." && strings.Count(rel, "/")+1 > MaxSharedDepth {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, err := statDAVEntry(dirRoot, rel)
		if err != nil {
			if d.IsDir() && rel != "." {
				return fs.SkipDir
			}
			return nil
		}
		*fileCount++
		if *fileCount > MaxClipboardFileCount {
			return errClipArchiveTooLarge
		}
		arcName := item.name
		if rel != "." {
			arcName = item.name + "/" + rel
		}
		if info.IsDir() {
			return tw.WriteHeader(&tar.Header{
				Typeflag: tar.TypeDir,
				Name:     arcName + "/",
				Mode:     0o755,
				ModTime:  info.ModTime(),
			})
		}
		if !isSharedRegularFile(info.Mode()) {
			return nil
		}
		if *writtenBytes+info.Size() > maxBytes {
			return errClipArchiveTooLarge
		}
		f, err := dirRoot.OpenFile(rel, os.O_RDONLY, 0)
		if err != nil {
			return nil
		}
		defer f.Close()
		if err := tw.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg,
			Name:     arcName,
			Size:     info.Size(),
			Mode:     0o644,
			ModTime:  info.ModTime(),
		}); err != nil {
			return err
		}
		n, err := io.CopyN(tw, f, info.Size())
		*writtenBytes += n
		return err
	})
}
