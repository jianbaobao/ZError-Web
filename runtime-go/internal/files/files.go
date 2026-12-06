// Package files implements the user-facing file store behind the web UI's
// import/export flows (phase B, batch B2).
//
// The desktop app reads and writes real paths through Tauri's fs plugin. In the
// browser there is no path, so the web bridge uploads the chosen file here and
// hands the page a `web-file://<id>` handle; `read_file` then fetches the bytes
// back. Exports do the reverse: the page POSTs the bytes and the browser saves
// the response.
package files

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// MaxSize caps a single upload (200 MiB, matching the share upload limit).
const MaxSize int64 = 200 << 20

// ErrNotFound is returned when an id does not resolve to a stored file.
var ErrNotFound = errors.New("文件不存在")

// ErrInvalidName is returned for names that cannot be stored safely.
var ErrInvalidName = errors.New("文件名无效")

// File is the metadata the UI needs.
type File struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
}

// Store keeps files in a single flat directory.
type Store struct {
	Root string
}

// New creates the directory if needed.
func New(root string) (*Store, error) {
	if err := os.MkdirAll(root, 0o777); err != nil {
		return nil, err
	}
	return &Store{Root: root}, nil
}

// Save streams r into a new file and returns its metadata.
func (s *Store) Save(name string, r io.Reader) (*File, error) {
	clean := sanitizeName(name)
	if clean == "" {
		clean = "未命名文件"
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(s.Root, id+"__"+clean)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
	if err != nil {
		return nil, err
	}
	written, copyErr := io.Copy(f, io.LimitReader(r, MaxSize+1))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(path)
		return nil, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return nil, closeErr
	}
	if written > MaxSize {
		_ = os.Remove(path)
		return nil, fmt.Errorf("文件超过 %d MB 上限", MaxSize>>20)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	return &File{ID: id, Name: clean, Size: written, Modified: info.ModTime().Format(time.RFC3339)}, nil
}

// List returns files newest first.
func (s *Store) List() ([]File, error) {
	entries, err := os.ReadDir(s.Root)
	if err != nil {
		if os.IsNotExist(err) {
			return []File{}, nil
		}
		return nil, err
	}
	out := make([]File, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		id, name, ok := splitStored(entry.Name())
		if !ok {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		out = append(out, File{
			ID:       id,
			Name:     name,
			Size:     info.Size(),
			Modified: info.ModTime().Format(time.RFC3339),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Modified > out[j].Modified })
	return out, nil
}

// Open returns the file handle and metadata for an id.
func (s *Store) Open(id string) (*os.File, *File, error) {
	path, name, err := s.resolve(id)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, &File{ID: id, Name: name, Size: info.Size(), Modified: info.ModTime().Format(time.RFC3339)}, nil
}

// Delete removes a stored file.
func (s *Store) Delete(id string) error {
	path, _, err := s.resolve(id)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

// resolve maps an id to its on-disk path, rejecting traversal attempts.
func (s *Store) resolve(id string) (path, name string, err error) {
	if id == "" || strings.ContainsAny(id, `/\`) || id == "." || id == ".." {
		return "", "", ErrInvalidName
	}
	entries, err := os.ReadDir(s.Root)
	if err != nil {
		return "", "", err
	}
	for _, entry := range entries {
		entryID, entryName, ok := splitStored(entry.Name())
		if ok && entryID == id {
			return filepath.Join(s.Root, entry.Name()), entryName, nil
		}
	}
	return "", "", ErrNotFound
}

// ContentType guesses a MIME type from the stored name.
func ContentType(name string) string {
	if ct := mime.TypeByExtension(filepath.Ext(name)); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

func splitStored(stored string) (id, name string, ok bool) {
	idx := strings.Index(stored, "__")
	if idx <= 0 {
		return "", "", false
	}
	return stored[:idx], stored[idx+2:], true
}

func newID() (string, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// sanitizeName keeps a display name that is safe on every filesystem.
func sanitizeName(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	name = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', '\x00', '\n', '\r', '\t':
			return '_'
		}
		return r
	}, name)
	name = strings.Trim(name, ". ")
	if len(name) > 180 {
		ext := filepath.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		name = name[:180-len(ext)] + ext
	}
	return name
}
