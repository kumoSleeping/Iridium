package prochost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/hold"
)

// probeHealth executes a lightweight loopback health check according to health ("port" or "http:/path").
func probeHealth(ctx context.Context, port int, health string) string {
	health = strings.TrimSpace(health)
	if health == "" {
		return ""
	}
	if port < 1 || port > 65535 {
		return "unhealthy"
	}
	probeCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()

	if health == "port" {
		var d net.Dialer
		conn, err := d.DialContext(probeCtx, "tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return "unhealthy"
		}
		_ = conn.Close()
		return "healthy"
	}
	if strings.HasPrefix(health, "http:") {
		p := strings.TrimPrefix(health, "http:")
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", port, p), nil)
		if err != nil {
			return "unhealthy"
		}
		client := &http.Client{Timeout: 1200 * time.Millisecond}
		resp, err := client.Do(req)
		if err != nil {
			return "unhealthy"
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 400 {
			return "healthy"
		}
		return "unhealthy"
	}
	return ""
}

// askWeb learns once per start whether a service's port serves a page: a port alone may be a
// game server or a database. A port not open yet is asked at the next poll, a slow one at the
// idle health cadence.
func (m *Manager) askWeb(ctx context.Context, ss *serviceState, now time.Time) {
	m.mu.Lock()
	port := ss.meta.Port
	due := port > 0 && ss.webPort != port && now.Sub(ss.webAsked) >= m.o.IdleHealthInterval
	m.mu.Unlock()
	if !due || probeHealth(ctx, port, "port") != "healthy" {
		return
	}
	web, answered := servesPage(ctx, port)
	m.mu.Lock()
	defer m.mu.Unlock()
	ss.webAsked = now
	if answered {
		ss.web, ss.webPort = web, port
	}
}

// servesPage asks a loopback port for / and tells whether it is a page (HTML, or a redirect to
// one). answered is false when it took too long to say.
func servesPage(ctx context.Context, port int) (web, answered bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	if err != nil {
		return false, true
	}
	req.Header.Set("Accept", "text/html")
	req.Close = true
	client := &http.Client{
		Timeout:       1200 * time.Millisecond,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		var ne net.Error
		return false, !(errors.As(err, &ne) && ne.Timeout()) && ctx.Err() == nil
	}
	_ = resp.Body.Close()
	redirect := resp.StatusCode >= 300 && resp.StatusCode < 400
	return redirect || strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html"), true
}

// SendStdin writes a single command line to a running managed process's hold input channel.
func (m *Manager) SendStdin(ctx context.Context, id, text string) error {
	m.mu.Lock()
	ss := m.services[id]
	m.mu.Unlock()
	if ss == nil {
		return ErrNotFound
	}
	if !hold.Alive(ss.dir) {
		return fmt.Errorf("%w: service %s is not running", ErrBadSpec, id)
	}
	in := hold.NewInput(ss.dir)
	defer in.Close()
	if !in.Ready() {
		return fmt.Errorf("input channel for %s is not ready", id)
	}
	return in.WriteLine([]byte(strings.TrimRight(text, "\r\n")))
}

// WaitReady blocks until a started service passes its health probe (or port becomes reachable,
// or stays alive briefly when no probe is configured), or until it exits/times out.
// On failure/timeout, returns ready=false along with the tail of stderr/stdout for immediate diagnosis.
func (m *Manager) WaitReady(ctx context.Context, id string, timeout time.Duration) (ready bool, logs string, err error) {
	if timeout <= 0 {
		timeout = 12 * time.Second
	}
	m.mu.Lock()
	ss := m.services[id]
	var port int
	var health string
	if ss != nil {
		port = ss.meta.Port
		health = ss.meta.Health
	}
	m.mu.Unlock()
	if ss == nil {
		return false, "", ErrNotFound
	}

	effectiveHealth := health
	if effectiveHealth == "" && port > 0 {
		effectiveHealth = "port"
	}

	deadline := time.Now().Add(timeout)
	minStay := time.Now().Add(600 * time.Millisecond)
	for {
		if !hold.Alive(ss.dir) {
			out, errOut, _, _ := m.Logs(id, 40, "all")
			return false, combineStartupLogs(out, errOut), nil
		}
		if effectiveHealth != "" {
			if probeHealth(ctx, port, effectiveHealth) == "healthy" {
				m.mu.Lock()
				ss.healthState = "healthy"
				m.mu.Unlock()
				return true, "", nil
			}
		} else if time.Now().After(minStay) {
			return true, "", nil
		}
		if time.Now().After(deadline) {
			out, errOut, _, _ := m.Logs(id, 40, "all")
			return false, combineStartupLogs(out, errOut), nil
		}
		select {
		case <-ctx.Done():
			return false, "", ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func combineStartupLogs(out, errOut string) string {
	out = strings.TrimSpace(out)
	errOut = strings.TrimSpace(errOut)
	switch {
	case out != "" && errOut != "":
		return errOut + "\n--- stdout ---\n" + out
	case errOut != "":
		return errOut
	default:
		return out
	}
}

// LogChunk is one incremental log event delivered by FollowLogs (used by SSE log streaming).
type LogChunk struct {
	Stream string `json:"stream"` // "out" | "err"
	Text   string `json:"text"`
}

// FollowLogs emits the initial tail of out.log and err.log and then streams newly appended bytes
// until ctx is canceled. Handles rotation (file shrink) cleanly.
func (m *Manager) FollowLogs(ctx context.Context, id string, tailLines int, emit func(LogChunk) bool) error {
	dir, err := m.dirFor(id)
	if err != nil {
		return err
	}
	if tailLines <= 0 {
		tailLines = 200
	}
	outPath := filepath.Join(dir, hold.FileOutLog)
	errPath := filepath.Join(dir, hold.FileErrLog)

	outInit, outOff := readTailWithOffset(outPath, tailLines)
	if outInit != "" && !emit(LogChunk{Stream: "out", Text: outInit}) {
		return nil
	}
	errInit, errOff := readTailWithOffset(errPath, tailLines)
	if errInit != "" && !emit(LogChunk{Stream: "err", Text: errInit}) {
		return nil
	}

	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if chunk, next := readAppended(outPath, outOff); chunk != "" {
				outOff = next
				if !emit(LogChunk{Stream: "out", Text: chunk}) {
					return nil
				}
			} else {
				outOff = next
			}
			if chunk, next := readAppended(errPath, errOff); chunk != "" {
				errOff = next
				if !emit(LogChunk{Stream: "err", Text: chunk}) {
					return nil
				}
			} else {
				errOff = next
			}
		}
	}
}

func readTailWithOffset(path string, lines int) (string, int64) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return "", 0
	}
	size := st.Size()
	start := int64(0)
	if size > maxLogTail {
		start = size - maxLogTail
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return "", size
	}
	buf, err := io.ReadAll(f)
	if err != nil {
		return "", size
	}
	text := string(buf)
	if start > 0 {
		if idx := strings.IndexByte(text, '\n'); idx >= 0 {
			text = text[idx+1:]
		}
	}
	parts := strings.Split(text, "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n"), size
}

func readAppended(path string, off int64) (string, int64) {
	f, err := os.Open(path)
	if err != nil {
		return "", off
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", off
	}
	size := st.Size()
	if size < off {
		// Rotated to .1 -> start from 0 of the new file.
		off = 0
	}
	if size == off {
		return "", off
	}
	if size-off > maxLogTail {
		off = size - maxLogTail
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return "", off
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxLogTail))
	if err != nil {
		return "", off
	}
	return string(buf), off + int64(len(buf))
}
