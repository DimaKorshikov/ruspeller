package ruspell

import (
	"bytes"
	"io/fs"
	"path"
	"sync"
	"time"
)

// MemoryFS is a concurrency-safe in-memory fs.FS designed for LoadMemory,
// browser WebAssembly (thin profile), and unit tests without disk I/O.
type MemoryFS struct {
	mu    sync.RWMutex
	files map[string][]byte
}

// NewMemoryFS creates an in-memory filesystem initialized with files.
func NewMemoryFS(files map[string][]byte) *MemoryFS {
	m := &MemoryFS{files: make(map[string][]byte, len(files))}
	for k, v := range files {
		m.Put(k, v)
	}
	return m
}

// Put stores a copy of data under the normalized file name.
func (m *MemoryFS) Put(name string, data []byte) {
	clean := path.Clean(name)
	cp := make([]byte, len(data))
	copy(cp, data)
	m.mu.Lock()
	m.files[clean] = cp
	m.mu.Unlock()
}

// Open implements fs.FS.
func (m *MemoryFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	clean := path.Clean(name)
	m.mu.RLock()
	data, ok := m.files[clean]
	m.mu.RUnlock()
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &memFile{name: path.Base(clean), data: data, r: bytes.NewReader(data)}, nil
}

type memFile struct {
	name string
	data []byte
	r    *bytes.Reader
}

func (f *memFile) Stat() (fs.FileInfo, error) { return memFileInfo{f.name, int64(len(f.data))}, nil }
func (f *memFile) Read(p []byte) (int, error) { return f.r.Read(p) }
func (f *memFile) Close() error               { return nil }

type memFileInfo struct {
	name string
	size int64
}

func (fi memFileInfo) Name() string       { return fi.name }
func (fi memFileInfo) Size() int64        { return fi.size }
func (fi memFileInfo) Mode() fs.FileMode  { return 0o444 }
func (fi memFileInfo) ModTime() time.Time { return time.Time{} }
func (fi memFileInfo) IsDir() bool        { return false }
func (fi memFileInfo) Sys() any           { return nil }
