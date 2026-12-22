package hold

import (
	"io"
	"os"
	"sync"
)

// BoundedWriter appends to path and rotates path -> path+".1" once size exceeds
// maxBytes, keeping total disk usage per stream bounded to at most 2*maxBytes.
type BoundedWriter = boundedWriter

// NewBoundedWriter opens path for bounded append-and-rotate logging capped at 2*maxBytes on disk.
func NewBoundedWriter(path string, maxBytes int64) (*BoundedWriter, error) {
	return newBoundedWriter(path, maxBytes)
}

type boundedWriter struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	f        *os.File
	size     int64
}

func newBoundedWriter(path string, maxBytes int64) (*boundedWriter, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	var size int64
	if st, err := f.Stat(); err == nil {
		size = st.Size()
	}
	return &boundedWriter{path: path, maxBytes: maxBytes, f: f, size: size}, nil
}

func (w *boundedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return 0, os.ErrClosed
	}
	if w.maxBytes <= 0 {
		n, err := w.f.Write(p)
		w.size += int64(n)
		return n, err
	}
	written := 0
	for len(p) > 0 {
		if w.size >= w.maxBytes || (w.size > 0 && w.size+int64(len(p)) > w.maxBytes) {
			if err := w.rotateLocked(); err != nil {
				return written, err
			}
		}
		rem := w.maxBytes - w.size
		chunk := p
		if int64(len(chunk)) > rem {
			chunk = p[:rem]
		}
		n, err := w.f.Write(chunk)
		w.size += int64(n)
		written += n
		p = p[n:]
		if err != nil {
			return written, err
		}
	}
	return written, nil
}

func (w *boundedWriter) rotateLocked() error {
	_ = w.f.Close()
	w.f = nil
	_ = os.Rename(w.path, w.path+".1")
	f, err := os.OpenFile(w.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w.f = f
	w.size = 0
	return nil
}

func (w *boundedWriter) Size() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.size
}

func (w *boundedWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

var _ io.WriteCloser = (*boundedWriter)(nil)
