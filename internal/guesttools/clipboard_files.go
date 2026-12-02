package guesttools

import (
	"archive/tar"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf16"
)

const (
	cfHDrop                 = 15
	dropFilesHeaderSize     = 20
	MaxClipboardFileCount   = 2000
	MaxClipboardFileBatches = 3
	clipStagingMaxAge       = 30 * time.Minute
	tarStreamSlackBytes     = 2 << 20 // Tar headers and 512-byte padding overhead
)

var (
	errClipArchiveTooLarge = errors.New("clipboard file archive exceeds limit")
	errClipArchiveInvalid  = errors.New("invalid clipboard file archive")
	errClipStagingUnset    = errors.New("clipboard file staging directory not configured")
)

type clipBatchManifest struct {
	Batch           string   `json:"batch"`
	Items           []string `json:"items"`
	TotalBytes      int64    `json:"total_bytes"`
	ExceedsTarLimit bool     `json:"exceeds_tar_limit,omitempty"`
}

type clipBatchItem struct {
	name      string
	hostPath  string
	parentDir string
	baseName  string
	dirRoot   sharedRoot
	isDir     bool
	size      int64
	modNano   int64
}

type clipHostBatch struct {
	id              string
	hash            string
	createdAt       time.Time
	order           []string
	items           map[string]clipBatchItem
	totalBytes      int64
	scannedLimit    int64
	exceedsTarLimit bool
}

type clipGuestBatch struct {
	id        string
	dir       string
	createdAt time.Time
}

// SetClipStagingDir sets the root directory under DataRoot (e.g. <DataRoot>/tmp/clip-files)
// used to unpack guest-to-host file clipboard archives. Any stale residue in dir is cleared.
func (s *Server) SetClipStagingDir(dir string) {
	clean := ""
	if strings.TrimSpace(dir) != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			clean = abs
		} else {
			clean = filepath.Clean(dir)
		}
	}
	s.mu.Lock()
	old := s.clipStagingDir
	if old == clean {
		s.mu.Unlock()
		return
	}
	s.clipStagingDir = clean
	s.clipGuestBatches = make(map[string][]clipGuestBatch)
	s.mu.Unlock()

	if old != "" && old != clean {
		_ = os.RemoveAll(old)
	}
	if clean != "" {
		_ = os.RemoveAll(clean)
	}
}

func (s *Server) clearAllClipFiles() {
	s.mu.Lock()
	staging := s.clipStagingDir
	s.clipHostBatches = make(map[string][]*clipHostBatch)
	s.clipGuestBatches = make(map[string][]clipGuestBatch)
	s.clipDAVHandlers = make(map[string]*clipDAVEntry)
	s.mu.Unlock()

	if staging != "" {
		_ = os.RemoveAll(staging)
	}
}

func (s *Server) clearVMClipFiles(vmKey string) {
	vmKey = normalizeVMRegistryKey(vmKey)
	s.mu.Lock()
	staging := s.clipStagingDir
	batches := s.clipGuestBatches[vmKey]
	delete(s.clipHostBatches, vmKey)
	delete(s.clipGuestBatches, vmKey)
	delete(s.clipDAVHandlers, vmKey)
	s.mu.Unlock()

	for _, b := range batches {
		if b.dir != "" {
			_ = os.RemoveAll(b.dir)
		}
	}
	if staging != "" {
		_ = os.RemoveAll(filepath.Join(staging, vmStagingSubdir(vmKey)))
	}
}

func batchDirOwnsAnyClipFile(batchDir string, clipFiles []string) bool {
	if batchDir == "" || len(clipFiles) == 0 {
		return false
	}
	cleanDir := filepath.Clean(batchDir)
	prefix := cleanDir + string(filepath.Separator)
	for _, f := range clipFiles {
		cf := filepath.Clean(f)
		if runtime.GOOS == "windows" {
			if strings.EqualFold(cf, cleanDir) || (len(cf) > len(prefix) && strings.EqualFold(cf[:len(prefix)], prefix)) {
				return true
			}
		} else if cf == cleanDir || strings.HasPrefix(cf, prefix) {
			return true
		}
	}
	return false
}

func (s *Server) hasExpiredClipStaging(now time.Time) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, list := range s.clipGuestBatches {
		for _, b := range list {
			if now.Sub(b.createdAt) > clipStagingMaxAge {
				return true
			}
		}
	}
	return false
}

func (s *Server) pruneExpiredClipStaging(now time.Time) {
	if !s.hasExpiredClipStaging(now) {
		return
	}
	curPayload, _, err := s.readClipboardState(false, true)
	if err != nil {
		// If the host clipboard is transiently locked, defer pruning so we never
		// delete a batch that is still referenced on CF_HDROP.
		return
	}
	var activeFiles []string
	if curPayload.Kind == ClipFiles {
		activeFiles = curPayload.Files
	}

	var toRemove []string
	s.mu.Lock()
	for vmKey, list := range s.clipGuestBatches {
		kept := list[:0]
		for _, b := range list {
			if now.Sub(b.createdAt) > clipStagingMaxAge && !batchDirOwnsAnyClipFile(b.dir, activeFiles) {
				if b.dir != "" {
					toRemove = append(toRemove, b.dir)
				}
				continue
			}
			kept = append(kept, b)
		}
		if len(kept) == 0 {
			delete(s.clipGuestBatches, vmKey)
		} else {
			s.clipGuestBatches[vmKey] = kept
		}
	}
	s.mu.Unlock()

	for _, dir := range toRemove {
		_ = os.RemoveAll(dir)
	}
}

func vmStagingSubdir(vmKey string) string {
	sum := sha256.Sum256([]byte(vmKey))
	return hex.EncodeToString(sum[:8])
}

func newClipBatchID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "b_" + hex.EncodeToString(raw[:]), nil
}

// encodeHDropBytes encodes a non-empty list of file paths into a Win32 CF_HDROP
// DROPFILES structure with UTF-16LE double-NUL-terminated paths.
func encodeHDropBytes(paths []string) ([]byte, error) {
	if len(paths) == 0 {
		return nil, errors.New("empty clipboard file list")
	}
	if len(paths) > MaxClipboardFileCount {
		return nil, fmt.Errorf("clipboard file list exceeds %d items", MaxClipboardFileCount)
	}
	var words []uint16
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" || strings.ContainsRune(p, 0) {
			return nil, errors.New("invalid clipboard file path")
		}
		p = filepath.Clean(p)
		words = append(words, utf16.Encode([]rune(p))...)
		words = append(words, 0)
	}
	words = append(words, 0) // terminating double-NUL

	out := make([]byte, dropFilesHeaderSize+len(words)*2)
	binary.LittleEndian.PutUint32(out[0:4], dropFilesHeaderSize) // pFiles
	binary.LittleEndian.PutUint32(out[4:8], 0)                   // pt.x
	binary.LittleEndian.PutUint32(out[8:12], 0)                  // pt.y
	binary.LittleEndian.PutUint32(out[12:16], 0)                 // fNC
	binary.LittleEndian.PutUint32(out[16:20], 1)                 // fWide = TRUE (UTF-16LE)
	for i, w := range words {
		binary.LittleEndian.PutUint16(out[dropFilesHeaderSize+i*2:], w)
	}
	return out, nil
}

// parseHDropBytes decodes a Win32 CF_HDROP DROPFILES memory block into paths.
func parseHDropBytes(raw []byte) ([]string, error) {
	if len(raw) < dropFilesHeaderSize {
		return nil, errors.New("CF_HDROP buffer too short")
	}
	offset := binary.LittleEndian.Uint32(raw[0:4])
	if offset < dropFilesHeaderSize || int(offset) >= len(raw) {
		return nil, errors.New("CF_HDROP offset out of bounds")
	}
	wide := binary.LittleEndian.Uint32(raw[16:20]) != 0
	payload := raw[offset:]

	var paths []string
	if wide {
		nWords := len(payload) / 2
		var cur []uint16
		for i := 0; i < nWords; i++ {
			u := binary.LittleEndian.Uint16(payload[i*2:])
			if u == 0 {
				if len(cur) == 0 {
					break
				}
				p := strings.TrimSpace(string(utf16.Decode(cur)))
				if p != "" {
					paths = append(paths, filepath.Clean(p))
					if len(paths) >= MaxClipboardFileCount {
						break
					}
				}
				cur = cur[:0]
				continue
			}
			cur = append(cur, u)
		}
	} else {
		for len(payload) > 0 {
			idx := strings.IndexByte(string(payload), 0)
			if idx < 0 {
				break
			}
			if idx == 0 {
				break
			}
			p := strings.TrimSpace(string(payload[:idx]))
			if p != "" {
				paths = append(paths, filepath.Clean(p))
				if len(paths) >= MaxClipboardFileCount {
					break
				}
			}
			payload = payload[idx+1:]
		}
	}
	return paths, nil
}

func uniqueClipEntryName(base string, used map[string]bool) string {
	if !used[base] {
		used[base] = true
		return base
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		stem = base
		ext = ""
	}
	for n := 2; ; n++ {
		cand := fmt.Sprintf("%s (%d)%s", stem, n, ext)
		if !used[cand] {
			used[cand] = true
			return cand
		}
	}
}

func sanitizeClipBaseName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "", false
	}
	if strings.ContainsAny(name, "\x00/\\") {
		return "", false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return name, true
}

func inspectHostClipPaths(paths []string) ([]clipBatchItem, string) {
	if len(paths) == 0 {
		return nil, textHash("")
	}
	seenHost := make(map[string]bool, len(paths))
	usedNames := make(map[string]bool, len(paths))
	items := make([]clipBatchItem, 0, min(len(paths), MaxClipboardFileCount))

	h := sha256.New()
	h.Write([]byte("files:"))

	for _, raw := range paths {
		if len(items) >= MaxClipboardFileCount {
			break
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, `\\.\`) {
			continue
		}
		abs, err := filepath.Abs(trimmed)
		if err != nil {
			continue
		}
		parentDir := filepath.Dir(abs)
		baseName := filepath.Base(abs)
		if parentDir == abs {
			// Never expose an entire drive root through clipboard selection.
			continue
		}
		if _, ok := sanitizeClipBaseName(baseName); !ok {
			continue
		}
		dedupKey := abs
		if seenHost[dedupKey] {
			continue
		}
		parentRoot, err := os.OpenRoot(parentDir)
		if err != nil {
			continue
		}
		info, statErr := statDAVEntry(parentRoot, baseName)
		_ = parentRoot.Close()
		if statErr != nil {
			continue
		}
		isDir := info.IsDir()
		if !isDir && !isSharedRegularFile(info.Mode()) {
			continue
		}
		var dRoot sharedRoot
		if isDir {
			dRoot = configureSharedRoot(abs)
			if dRoot.err != nil {
				continue
			}
		}
		seenHost[dedupKey] = true
		entryName := uniqueClipEntryName(baseName, usedNames)
		item := clipBatchItem{
			name:      entryName,
			hostPath:  abs,
			parentDir: parentDir,
			baseName:  baseName,
			dirRoot:   dRoot,
			isDir:     isDir,
			size:      info.Size(),
			modNano:   info.ModTime().UnixNano(),
		}
		items = append(items, item)
		kindTag := "f"
		if isDir {
			kindTag = "d"
		}
		_, _ = fmt.Fprintf(h, "%s|%s|%s|%d|%d\n", abs, entryName, kindTag, item.size, item.modNano)
	}
	if len(items) == 0 {
		return nil, textHash("")
	}
	return items, hex.EncodeToString(h.Sum(nil))
}

func clipFilesPayloadHash(paths []string) string {
	_, hash := inspectHostClipPaths(paths)
	return hash
}

func measureClipBatchBytes(items []clipBatchItem, limit int64) (int64, bool) {
	if limit <= 0 {
		limit = DefaultClipboardMaxFileBytes
	}
	var total int64
	count := 0
	for _, it := range items {
		count++
		if count > MaxClipboardFileCount {
			return total, true
		}
		if !it.isDir {
			total += it.size
			if total > limit {
				return total, true
			}
			continue
		}
		root, err := openSharedRoot(it.dirRoot, false)
		if err != nil {
			return total, true
		}
		exceeded := false
		_ = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
			if rel == "." {
				return walkErr
			}
			if walkErr != nil {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if strings.Count(rel, "/")+1 > MaxSharedDepth {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			info, err := statDAVEntry(root, rel)
			if err != nil {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			count++
			if count > MaxClipboardFileCount {
				exceeded = true
				return fs.SkipAll
			}
			if isSharedRegularFile(info.Mode()) {
				total += info.Size()
				if total > limit {
					exceeded = true
					return fs.SkipAll
				}
			}
			return nil
		})
		_ = root.Close()
		if exceeded {
			return total, true
		}
	}
	return total, false
}

func (s *Server) registerOrGetClipBatch(vmKey string, files []string, maxTarBytes int) (*clipHostBatch, bool) {
	items, hash := inspectHostClipPaths(files)
	if len(items) == 0 {
		return nil, false
	}
	vmKey = normalizeVMRegistryKey(vmKey)
	limit := int64(maxTarBytes)
	if limit <= 0 {
		limit = DefaultClipboardMaxFileBytes
	}

	s.mu.RLock()
	for _, existing := range s.clipHostBatches[vmKey] {
		if existing.hash == hash && existing.scannedLimit == limit {
			cp := *existing
			s.mu.RUnlock()
			return &cp, true
		}
	}
	s.mu.RUnlock()

	totalBytes, exceeds := measureClipBatchBytes(items, limit)
	id, err := newClipBatchID()
	if err != nil {
		return nil, false
	}
	order := make([]string, 0, len(items))
	byName := make(map[string]clipBatchItem, len(items))
	for _, it := range items {
		order = append(order, it.name)
		byName[it.name] = it
	}
	batch := &clipHostBatch{
		id:              id,
		hash:            hash,
		createdAt:       time.Now(),
		order:           order,
		items:           byName,
		totalBytes:      totalBytes,
		scannedLimit:    limit,
		exceedsTarLimit: exceeds,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clipHostBatches == nil {
		s.clipHostBatches = make(map[string][]*clipHostBatch)
	}
	list := s.clipHostBatches[vmKey]
	for i, existing := range list {
		if existing.hash == hash {
			existing.totalBytes = totalBytes
			existing.scannedLimit = limit
			existing.exceedsTarLimit = exceeds
			// Move reused batch to most-recent slot so it is evicted last.
			list = append(append(list[:i], list[i+1:]...), existing)
			s.clipHostBatches[vmKey] = list
			cp := *existing
			return &cp, true
		}
	}
	list = append(list, batch)
	if len(list) > MaxClipboardFileBatches {
		list = append([]*clipHostBatch(nil), list[len(list)-MaxClipboardFileBatches:]...)
	}
	s.clipHostBatches[vmKey] = list
	cp := *batch
	return &cp, true
}

func (s *Server) lookupClipHostBatch(vmKey, batchID string) *clipHostBatch {
	vmKey = normalizeVMRegistryKey(vmKey)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.clipboardActive {
		return nil
	}
	policy := s.globalClipPolicy
	if ov, ok := s.vmClipPolicies[vmKey]; ok {
		policy = ov
	}
	if !policy.Enabled || !policy.SyncFiles || policy.Direction == ClipboardGuestToHost {
		return nil
	}
	for _, b := range s.clipHostBatches[vmKey] {
		if b.id == batchID {
			cp := *b
			return &cp
		}
	}
	return nil
}

func (s *Server) listClipHostBatches(vmKey string) []*clipHostBatch {
	vmKey = normalizeVMRegistryKey(vmKey)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.clipboardActive {
		return nil
	}
	policy := s.globalClipPolicy
	if ov, ok := s.vmClipPolicies[vmKey]; ok {
		policy = ov
	}
	if !policy.Enabled || !policy.SyncFiles || policy.Direction == ClipboardGuestToHost {
		return nil
	}
	src := s.clipHostBatches[vmKey]
	if len(src) == 0 {
		return nil
	}
	out := make([]*clipHostBatch, len(src))
	for i, b := range src {
		cp := *b
		out[i] = &cp
	}
	return out
}

func acceptQueryHas(rawQuery, want string) bool {
	for _, part := range strings.Split(rawQuery, ",") {
		if strings.EqualFold(strings.TrimSpace(part), want) {
			return true
		}
	}
	return false
}

// --- Guest-to-Host streaming tar extraction & CF_HDROP write ---

var windowsReservedNames = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true,
	"com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true,
	"lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

func sanitizeArchiveSegment(seg string) (string, error) {
	if seg == "" || seg == "." || seg == ".." {
		return "", errClipArchiveInvalid
	}
	for _, r := range seg {
		if unicode.IsControl(r) {
			return "", errClipArchiveInvalid
		}
	}
	checkReserved := func(s string) bool {
		stem := s
		if dot := strings.IndexByte(stem, '.'); dot >= 0 {
			stem = stem[:dot]
		}
		return windowsReservedNames[strings.ToLower(strings.TrimSpace(stem))]
	}
	if checkReserved(seg) {
		return "", errClipArchiveInvalid
	}
	var b strings.Builder
	b.Grow(len(seg))
	for _, r := range seg {
		switch r {
		case ':', '*', '?', '"', '<', '>', '|':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.TrimRight(b.String(), ". ")
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		cleaned = "_"
	}
	if checkReserved(cleaned) {
		cleaned = "_" + cleaned
	}
	return cleaned, nil
}

func cleanClipArchivePath(raw string) (rel string, top string, skip bool, err error) {
	if strings.ContainsAny(raw, "\x00\\") {
		return "", "", false, errClipArchiveInvalid
	}
	trimmed := strings.TrimSuffix(raw, "/")
	for strings.HasPrefix(trimmed, "./") {
		trimmed = strings.TrimPrefix(trimmed, "./")
	}
	if trimmed == "" || trimmed == "." {
		return "", "", true, nil
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(trimmed, "/") {
		return "", "", false, errClipArchiveInvalid
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) == 0 || len(parts) > MaxSharedDepth {
		return "", "", false, errClipArchiveInvalid
	}
	// Skip macOS Finder metadata files before segment sanitization so "._foo" stays skipped.
	base := parts[len(parts)-1]
	if base == ".DS_Store" || strings.HasPrefix(base, "._") {
		return "", "", true, nil
	}
	sanitized := make([]string, len(parts))
	for i, seg := range parts {
		cleanSeg, segErr := sanitizeArchiveSegment(seg)
		if segErr != nil {
			return "", "", false, segErr
		}
		sanitized[i] = cleanSeg
	}
	clean := path.Clean(strings.Join(sanitized, "/"))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || !filepath.IsLocal(filepath.FromSlash(clean)) {
		return "", "", false, errClipArchiveInvalid
	}
	return clean, sanitized[0], false, nil
}

func mkdirAllInRoot(root *os.Root, relDir string) error {
	if relDir == "" || relDir == "." {
		return nil
	}
	parts := strings.Split(relDir, "/")
	cur := ""
	for _, seg := range parts {
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		err := root.Mkdir(cur, 0o755)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		info, statErr := statDAVEntry(root, cur)
		if statErr != nil {
			return statErr
		}
		if !info.IsDir() {
			return errClipArchiveInvalid
		}
	}
	return nil
}

func (s *Server) extractClipboardTar(vmKey string, body io.Reader, maxBytes int) (batchDir string, topPaths []string, err error) {
	vmKey = normalizeVMRegistryKey(vmKey)
	s.pruneExpiredClipStaging(time.Now())

	s.mu.RLock()
	stagingRoot := s.clipStagingDir
	s.mu.RUnlock()
	if stagingRoot == "" {
		return "", nil, errClipStagingUnset
	}

	batchID, err := newClipBatchID()
	if err != nil {
		return "", nil, err
	}
	vmDir := filepath.Join(stagingRoot, vmStagingSubdir(vmKey))
	batchDir = filepath.Join(vmDir, batchID)
	if err := os.MkdirAll(batchDir, 0o700); err != nil {
		return "", nil, err
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = os.RemoveAll(batchDir)
		}
	}()

	root, err := os.OpenRoot(batchDir)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()

	limit := int64(maxBytes)
	if limit <= 0 {
		limit = DefaultClipboardMaxFileBytes
	}
	streamCap := limit + tarStreamSlackBytes
	lr := &io.LimitedReader{R: body, N: streamCap + 1}
	tr := tar.NewReader(lr)

	var (
		totalBytes int64
		entryCount int
		topOrder   []string
		topSeen    = make(map[string]bool)
		dirTimes   []struct {
			rel string
			mod time.Time
		}
	)

	for {
		hdr, nextErr := tr.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			if lr.N <= 0 {
				return "", nil, errClipArchiveTooLarge
			}
			return "", nil, fmt.Errorf("%w: %v", errClipArchiveInvalid, nextErr)
		}
		if lr.N <= 0 {
			return "", nil, errClipArchiveTooLarge
		}

		switch hdr.Typeflag {
		case tar.TypeXGlobalHeader:
			continue
		case tar.TypeDir, tar.TypeReg, tar.TypeRegA:
		default:
			// Reject symlinks, hardlinks, FIFOs, and device nodes unconditionally.
			return "", nil, fmt.Errorf("%w: unsupported tar entry type %d", errClipArchiveInvalid, hdr.Typeflag)
		}

		cleanRel, topName, skip, cleanErr := cleanClipArchivePath(hdr.Name)
		if cleanErr != nil {
			return "", nil, cleanErr
		}
		if skip {
			continue
		}

		entryCount++
		if entryCount > MaxClipboardFileCount {
			return "", nil, errClipArchiveTooLarge
		}
		if hdr.Size < 0 || totalBytes+hdr.Size > limit {
			return "", nil, errClipArchiveTooLarge
		}

		if hdr.Typeflag == tar.TypeDir {
			if !topSeen[topName] {
				topSeen[topName] = true
				topOrder = append(topOrder, topName)
			}
			if err := mkdirAllInRoot(root, cleanRel); err != nil {
				return "", nil, err
			}
			if !hdr.ModTime.IsZero() {
				dirTimes = append(dirTimes, struct {
					rel string
					mod time.Time
				}{rel: cleanRel, mod: hdr.ModTime})
			}
			continue
		}

		parentRel := path.Dir(cleanRel)
		if parentRel != "." {
			if err := mkdirAllInRoot(root, parentRel); err != nil {
				return "", nil, err
			}
		}
		targetRel := cleanRel
		outFile, err := root.OpenFile(targetRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			baseName := path.Base(cleanRel)
			ext := path.Ext(baseName)
			stem := strings.TrimSuffix(baseName, ext)
			if stem == "" {
				stem, ext = baseName, ""
			}
			for dup := 2; dup <= MaxClipboardFileCount+2; dup++ {
				candBase := fmt.Sprintf("%s (%d)%s", stem, dup, ext)
				if parentRel == "." {
					targetRel = candBase
				} else {
					targetRel = parentRel + "/" + candBase
				}
				outFile, err = root.OpenFile(targetRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
				if !errors.Is(err, fs.ErrExist) {
					if parentRel == "." {
						topName = candBase
					}
					break
				}
			}
		}
		if err != nil {
			return "", nil, fmt.Errorf("%w: %v", errClipArchiveInvalid, err)
		}
		if !topSeen[topName] {
			topSeen[topName] = true
			topOrder = append(topOrder, topName)
		}
		written, copyErr := io.Copy(outFile, io.LimitReader(tr, hdr.Size+1))
		closeErr := outFile.Close()
		if copyErr != nil || closeErr != nil {
			return "", nil, errors.Join(copyErr, closeErr)
		}
		if written != hdr.Size {
			return "", nil, errClipArchiveInvalid
		}
		totalBytes += written
		if totalBytes > limit {
			return "", nil, errClipArchiveTooLarge
		}
		if !hdr.ModTime.IsZero() {
			_ = os.Chtimes(filepath.Join(batchDir, filepath.FromSlash(targetRel)), hdr.ModTime, hdr.ModTime)
		}
	}

	if len(topOrder) == 0 {
		return "", nil, fmt.Errorf("%w: empty file archive", errClipArchiveInvalid)
	}

	// Restore directory mtimes bottom-up after writing child files.
	for i := len(dirTimes) - 1; i >= 0; i-- {
		_ = os.Chtimes(filepath.Join(batchDir, filepath.FromSlash(dirTimes[i].rel)), dirTimes[i].mod, dirTimes[i].mod)
	}

	topPaths = make([]string, 0, len(topOrder))
	for _, name := range topOrder {
		topPaths = append(topPaths, filepath.Join(batchDir, name))
	}
	cleanupOnErr = false
	return batchDir, topPaths, nil
}

func (s *Server) commitGuestClipBatch(vmKey, batchDir string) {
	vmKey = normalizeVMRegistryKey(vmKey)
	var evicted []string
	s.mu.Lock()
	if s.clipGuestBatches == nil {
		s.clipGuestBatches = make(map[string][]clipGuestBatch)
	}
	list := append(s.clipGuestBatches[vmKey], clipGuestBatch{
		id:        filepath.Base(batchDir),
		dir:       batchDir,
		createdAt: time.Now(),
	})
	if len(list) > MaxClipboardFileBatches {
		cutoff := len(list) - MaxClipboardFileBatches
		for _, old := range list[:cutoff] {
			if old.dir != "" {
				evicted = append(evicted, old.dir)
			}
		}
		list = append([]clipGuestBatch(nil), list[cutoff:]...)
	}
	s.clipGuestBatches[vmKey] = list
	s.mu.Unlock()

	for _, dir := range evicted {
		_ = os.RemoveAll(dir)
	}
}

func (s *Server) postClipboardFiles(w http.ResponseWriter, r *http.Request, vmKey string, policy ClipboardPolicy) {
	if policy.Direction == ClipboardHostToGuest || !policy.SyncFiles {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	var baseSeq *uint32
	if raw := r.Header.Get("X-Clip-Base-Seq"); policy.Direction != ClipboardGuestToHost && raw != "" {
		n, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			http.Error(w, "invalid X-Clip-Base-Seq", http.StatusBadRequest)
			return
		}
		base := uint32(n)
		baseSeq = &base
		if curSeq := s.clip.SequenceNumber(); curSeq != base {
			setClipboardSeq(w, curSeq)
			http.Error(w, errClipboardConflict.Error(), http.StatusConflict)
			return
		}
	}

	batchDir, topPaths, err := s.extractClipboardTar(vmKey, r.Body, policy.MaxFileBytes)
	if err != nil {
		switch {
		case errors.Is(err, errClipArchiveTooLarge):
			http.Error(w, "clipboard files too large", http.StatusRequestEntityTooLarge)
		case errors.Is(err, errClipArchiveInvalid):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, errClipStagingUnset):
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
		default:
			atomic.AddUint64(&s.clipStatsErr, 1)
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}

	payload := ClipPayload{Kind: ClipFiles, Files: topPaths}
	seq, err := s.applyClipboardPost(payload, baseSeq)
	if errors.Is(err, errClipboardConflict) {
		_ = os.RemoveAll(batchDir)
		setClipboardSeq(w, seq)
		http.Error(w, errClipboardConflict.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		_ = os.RemoveAll(batchDir)
		atomic.AddUint64(&s.clipStatsErr, 1)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	s.commitGuestClipBatch(vmKey, batchDir)
	s.touchLastSeen(vmKey)
	h := payloadHash(payload)
	setClipboardSeq(w, seq)
	w.Header().Set("X-Clip-Kind", string(ClipFiles))
	w.Header().Set("X-Clip-Hash", h)
	w.WriteHeader(http.StatusOK)
}

func clipPayloadEqual(a, b ClipPayload) bool {
	if a.Kind != b.Kind {
		return false
	}
	if a.Kind == ClipFiles {
		return slices.Equal(a.Files, b.Files)
	}
	return string(a.Data) == string(b.Data)
}
