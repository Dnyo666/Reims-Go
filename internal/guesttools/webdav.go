package guesttools

import (
	"context"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/net/webdav"
)

// safeWebDAVFS wraps webdav.Dir to guarantee every path stays strictly inside
// rootAbs and never traverses symlinks escaping the shared directory.
type safeWebDAVFS struct {
	rootAbs string
	inner   webdav.Dir
}

func newSafeWebDAVFS(root string) (*safeWebDAVFS, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	return &safeWebDAVFS{
		rootAbs: abs,
		inner:   webdav.Dir(abs),
	}, nil
}

func (f *safeWebDAVFS) validate(name string) error {
	if strings.ContainsRune(name, 0) || strings.Contains(name, `\`) {
		return os.ErrInvalid
	}
	clean := path.Clean("/" + name)
	rel := strings.TrimPrefix(clean, "/")
	full := filepath.Join(f.rootAbs, filepath.FromSlash(rel))
	relBack, err := filepath.Rel(f.rootAbs, full)
	if err != nil || strings.HasPrefix(relBack, "..") || filepath.IsAbs(relBack) {
		return os.ErrPermission
	}
	// Reject existing symlinks inside the tree so host files outside rootAbs cannot be exposed.
	if info, err := os.Lstat(full); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return os.ErrPermission
	}
	return nil
}

func (f *safeWebDAVFS) Mkdir(ctx context.Context, name string, perm os.FileMode) error {
	if err := f.validate(name); err != nil {
		return err
	}
	return f.inner.Mkdir(ctx, name, perm)
}

func (f *safeWebDAVFS) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	if err := f.validate(name); err != nil {
		return nil, err
	}
	return f.inner.OpenFile(ctx, name, flag, perm)
}

func (f *safeWebDAVFS) RemoveAll(ctx context.Context, name string) error {
	if err := f.validate(name); err != nil {
		return err
	}
	// Never allow deleting the shared directory root itself.
	if path.Clean("/"+name) == "/" {
		return os.ErrPermission
	}
	return f.inner.RemoveAll(ctx, name)
}

func (f *safeWebDAVFS) Rename(ctx context.Context, oldName, newName string) error {
	if err := f.validate(oldName); err != nil {
		return err
	}
	if err := f.validate(newName); err != nil {
		return err
	}
	return f.inner.Rename(ctx, oldName, newName)
}

func (f *safeWebDAVFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	if err := f.validate(name); err != nil {
		return nil, err
	}
	return f.inner.Stat(ctx, name)
}

// handleWebDAV serves RFC 4918 WebDAV at /dav/<vmName>/... authenticated via
// HTTP Basic (username "reims", password = per-VM 256-bit token) or Bearer token.
func (s *Server) handleWebDAV(w http.ResponseWriter, r *http.Request) {
	vm := s.authenticate(r)
	if vm == nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="ReimsShare"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	// Extract requested VM name from /dav/<vmName>/...
	trimmed := strings.TrimPrefix(r.URL.Path, "/dav/")
	vmPart := trimmed
	if idx := strings.IndexByte(trimmed, '/'); idx >= 0 {
		vmPart = trimmed[:idx]
	}
	if vmPart == "" || vmPart != vm.name {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	drivePrefix := vm.name + "/drives/"
	if strings.HasPrefix(trimmed, drivePrefix) {
		s.handleDriveWebDAV(w, r, vm, strings.TrimPrefix(trimmed, drivePrefix))
		return
	}
	if vm.sharedDir == "" {
		http.Error(w, "shared directory not configured", http.StatusNotFound)
		return
	}

	handler, err := s.getOrCreateDAVHandler(vm.key, vm.name, vm.sharedDir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	handler.ServeHTTP(w, r)
}

func (s *Server) handleDriveWebDAV(w http.ResponseWriter, r *http.Request, vm *registeredVM, drivePath string) {
	if !vm.driveSharingEnabled {
		http.Error(w, "drive sharing disabled", http.StatusForbidden)
		return
	}
	if r.Method == "PROPFIND" {
		depth := strings.TrimSpace(r.Header.Get("Depth"))
		if depth == "" {
			depth = "1"
			r.Header.Set("Depth", depth)
		}
		if depth != "0" && depth != "1" {
			http.Error(w, "drive PROPFIND requires Depth: 0 or 1", http.StatusBadRequest)
			return
		}
	}
	if !allowReadOnlyDAV(w, r) {
		return
	}
	driveSegment := drivePath
	if idx := strings.IndexByte(driveSegment, '/'); idx >= 0 {
		driveSegment = driveSegment[:idx]
	}
	drive, ok := NormalizeDriveLetter(driveSegment)
	if !ok || driveSegment != drive {
		http.Error(w, "invalid drive", http.StatusBadRequest)
		return
	}
	root, ok := vm.sharedDriveRoots[drive]
	if !ok {
		http.Error(w, "drive not shared", http.StatusForbidden)
		return
	}
	handler, err := s.getOrCreateDriveDAVHandler(vm.key, vm.name, drive, root)
	if err != nil {
		http.Error(w, "drive unavailable", http.StatusNotFound)
		return
	}
	handler.ServeHTTP(w, r)
}

func (s *Server) getOrCreateDriveDAVHandler(vmKey, vmName, drive, root string) (*webdav.Handler, error) {
	key := vmKey + "/drives/" + drive
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur := s.davHandlers[key]; cur != nil && s.davRoots[key] == root {
		return cur, nil
	}
	fsys, err := newReadOnlyDriveFS(root)
	if err != nil {
		return nil, err
	}
	h := &webdav.Handler{
		Prefix:     "/dav/" + vmName + "/drives/" + drive,
		FileSystem: fsys,
		LockSystem: webdav.NewMemLS(),
	}
	s.davHandlers[key] = h
	s.davRoots[key] = root
	return h, nil
}

func (s *Server) getOrCreateDAVHandler(vmKey, vmName, sharedDir string) (*webdav.Handler, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur := s.davHandlers[vmKey]; cur != nil && s.davRoots[vmKey] == sharedDir {
		return cur, nil
	}
	fsys, err := newSafeWebDAVFS(sharedDir)
	if err != nil {
		return nil, err
	}
	h := &webdav.Handler{
		Prefix:     "/dav/" + vmName,
		FileSystem: fsys,
		LockSystem: webdav.NewMemLS(),
	}
	s.davHandlers[vmKey] = h
	s.davRoots[vmKey] = sharedDir
	return h, nil
}
