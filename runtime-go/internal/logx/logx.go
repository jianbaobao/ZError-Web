package logx

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// maxSize is the rotation threshold for a single log file.
const maxSize = 5 << 20 // 5 MiB

// Logger writes timestamped lines to stderr and, when a path is set, to a
// size-rotated file. It is safe for concurrent use.
type Logger struct {
	mu   sync.Mutex
	file *os.File
	path string
	out  io.Writer
}

// New creates a logger writing to stderr and the given file.
func New(path string) *Logger {
	l := &Logger{path: path, out: os.Stderr}
	if path == "" {
		return l
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "logx: cannot create log dir: %v\n", err)
		return l
	}
	l.open()
	return l
}

func (l *Logger) open() {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		fmt.Fprintf(os.Stderr, "logx: cannot open %s: %v\n", l.path, err)
		return
	}
	l.file = f
}

func (l *Logger) rotateIfNeeded() {
	if l.file == nil {
		return
	}
	info, err := l.file.Stat()
	if err != nil || info.Size() < maxSize {
		return
	}
	l.file.Close()
	_ = os.Rename(l.path, l.path+".1")
	l.open()
}

// Printf writes one log line.
func (l *Logger) Printf(format string, args ...any) {
	line := fmt.Sprintf("[%s] %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rotateIfNeeded()
	_, _ = io.WriteString(l.out, line)
	if l.file != nil {
		_, _ = io.WriteString(l.file, line)
	}
}

// Close releases the log file.
func (l *Logger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}
