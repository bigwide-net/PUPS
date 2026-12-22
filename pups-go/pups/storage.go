package pups

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// CONTENT_ETAG_MAX: files up to this size get a content hash as ETag; larger ones a hash of size, mtime and inode.
const CONTENT_ETAG_MAX = 1024 * 1024

// FileStore keeps the uploaded files on disk: storage path `/a/b.json` is `<root>/a/b.json`. Paths are validated
// before they get here; FileStore also makes sure that no symbolic link leads out of the root. Writes go to a temp
// file first, then are renamed into place.
type FileStore struct {
	Root     string
	realRoot string
	// mu is the storage lock (Locked()): pups-php's flock on .pups-lock. One server process owns the data directory.
	mu sync.Mutex
}

// FileInfo is FileStore.Stat()'s answer.
type FileInfo struct {
	Abs   string
	Size  int64
	Mtime int64
	ETag  string
}

func NewFileStore(root string) *FileStore {
	if err := os.MkdirAll(root, 0o755); err != nil {
		runtimeError("Cannot create the storage directory %s", root)
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		runtimeError("Cannot resolve the storage directory %s", root)
	}
	return &FileStore{Root: root, realRoot: real}
}

// Abs is the absolute file name of a storage path, after checking that it stays inside the root.
func (f *FileStore) Abs(storagePath string) string {
	abs := f.Root + storagePath
	existing := abs
	for !fileExists(existing) && existing != f.Root {
		existing = filepath.Dir(existing)
	}
	real, err := filepath.EvalSymlinks(existing)
	if err != nil || real != f.realRoot && !strings.HasPrefix(real, f.realRoot+string(filepath.Separator)) {
		runtimeError("Storage path leads out of the storage directory: %s", storagePath)
	}
	return abs
}

// Stat describes a regular file, or is nil.
func (f *FileStore) Stat(storagePath string) *FileInfo {
	abs := f.Abs(storagePath)
	st, err := os.Lstat(abs)
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	return &FileInfo{Abs: abs, Size: st.Size(), Mtime: st.ModTime().Unix(), ETag: etag(abs, st)}
}

// Read is the content of a file, or nil.
func (f *FileStore) Read(storagePath string) *string {
	info := f.Stat(storagePath)
	if info == nil {
		return nil
	}
	b, err := os.ReadFile(info.Abs)
	if err != nil {
		return nil
	}
	s := string(b)
	return &s
}

// TempFile is a temp file name in the storage root for an upload; its name starts with a dot, so the API can never
// reach it.
func (f *FileStore) TempFile() string {
	dir := f.Root + "/.pups-tmp"
	os.MkdirAll(dir, 0o755)
	// Leftovers of crashed requests.
	old, _ := filepath.Glob(dir + "/*.tmp")
	for _, x := range old {
		if st, err := os.Stat(x); err == nil && st.ModTime().Before(time.Now().Add(-time.Hour)) {
			os.Remove(x)
		}
	}
	return dir + "/" + randomToken(9) + ".tmp"
}

// exactCase panics 409 if a file or folder on the way to storagePath exists with the same name in other upper and
// lower case. On a case-insensitive disk (macOS, Windows) `/FEED.json` is `/feed.json`, and would get past every
// check that compares paths, such as which files only the server writes; on other disks it keeps one name per file.
func (f *FileStore) exactCase(storagePath string) {
	dir := f.Root
	for _, seg := range strings.Split(strings.TrimLeft(storagePath, "/"), "/") {
		if !isDir(dir) {
			return
		}
		lower := strings.ToLower(seg)
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.Name() != seg && strings.ToLower(e.Name()) == lower {
				fail(409, "conflict", fmt.Sprintf(`"%s" exists already, in other upper and lower case`, e.Name()))
			}
		}
		dir += "/" + seg
	}
}

// Commit moves a temp file into place and returns the new ETag. Panics 409 if a directory is in the way.
func (f *FileStore) Commit(storagePath, tmp string) string {
	abs := f.Abs(storagePath)
	f.exactCase(storagePath)
	dir := filepath.Dir(abs)
	if err := os.MkdirAll(dir, 0o755); err != nil || !isDir(dir) {
		fail(409, "conflict", "A file is in the way of a folder of this path")
	}
	if isDir(abs) {
		fail(409, "conflict", "A folder exists at this path")
	}
	os.Chmod(tmp, 0o644)
	if err := os.Rename(tmp, abs); err != nil {
		runtimeError("Cannot write %s", abs)
	}
	return f.Stat(storagePath).ETag
}

// Write writes a small file (host-meta.json) and returns the new ETag.
func (f *FileStore) Write(storagePath, content string) string {
	tmp := f.TempFile()
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		runtimeError("Cannot write %s", tmp)
	}
	return f.Commit(storagePath, tmp)
}

func (f *FileStore) Delete(storagePath string) {
	abs := f.Abs(storagePath)
	f.exactCase(storagePath)
	if err := os.Remove(abs); err != nil {
		runtimeError("Cannot delete %s", abs)
	}
}

// DeleteDir deletes a whole directory, e.g. an app's `/appdata/<client-host>/`. Returns the number of files deleted.
func (f *FileStore) DeleteDir(storagePath string) int {
	abs := strings.TrimRight(f.Abs(storagePath), "/")
	st, err := os.Lstat(abs)
	if err != nil || !st.IsDir() {
		return 0
	}
	n := 0
	filepath.Walk(abs, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			n++
		}
		return nil
	})
	os.RemoveAll(abs)
	return n
}

// Used is the number of bytes stored, without PUPS's own files (lock, temp files).
func (f *FileStore) Used() int64 {
	var sum int64
	filepath.Walk(f.Root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel := strings.TrimPrefix(p, f.Root+"/")
		if info.Mode().IsRegular() && !strings.HasPrefix(rel, ".pups-") && rel != ".htaccess" {
			sum += info.Size()
		}
		return nil
	})
	return sum
}

// lockedFiles runs fn while holding the storage lock, so that a precondition check and the write that follows can't
// be interleaved with another request, and returns its result. Not re-entrant: pups-php never nests it either.
func lockedFiles[T any](f *FileStore, fn func() T) T {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fn()
}

// Locked is lockedFiles() without a result.
func (f *FileStore) Locked(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// etag is a quoted strong ETag: the SHA-256 of the content, or for large files of size, mtime and inode.
func etag(abs string, st os.FileInfo) string {
	if st.Size() <= CONTENT_ETAG_MAX {
		fh, err := os.Open(abs)
		if err == nil {
			defer fh.Close()
			h := sha256.New()
			io.Copy(h, fh)
			return `"` + b64url(h.Sum(nil)) + `"`
		}
	}
	var ino uint64
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		ino = uint64(s.Ino)
	}
	return `"` + sha256b64(fmt.Sprintf("%d-%d-%d", st.Size(), st.ModTime().Unix(), ino)) + `"`
}

// --- File system helpers ---------------------------------------------------------------

func fileExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// readFile is file_get_contents(), or nil.
func readFile(p string) *string {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	s := string(b)
	return &s
}

// readFileOr is the content of a file, or def.
func readFileOr(p, def string) string {
	if s := readFile(p); s != nil {
		return *s
	}
	return def
}

// writeAtomic writes a file atomically: a temp file in the same directory, then rename. mode defaults to 0600.
func writeAtomic(file, content string, mode ...os.FileMode) {
	m := os.FileMode(0o600)
	if len(mode) > 0 {
		m = mode[0]
	}
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		runtimeError("Cannot create the directory %s", dir)
	}
	tmp := dir + "/." + filepath.Base(file) + "." + randomToken(6) + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), m); err != nil {
		runtimeError("Cannot write %s", tmp)
	}
	os.Chmod(tmp, m)
	if err := os.Rename(tmp, file); err != nil {
		os.Remove(tmp)
		runtimeError("Cannot write %s", file)
	}
}
