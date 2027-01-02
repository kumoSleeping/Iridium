package connectscript_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/connectscript"
	"github.com/kumoSleeping/iridium/internal/folder"
	"github.com/kumoSleeping/iridium/internal/passthrough"
	"github.com/kumoSleeping/iridium/internal/remote"
	"github.com/kumoSleeping/iridium/internal/remote/wire"
)

// The scripts are served with the address they came from written in (connect.py reads it from its
// config file).
func TestServeScripts(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/connect.sh", "/connect.py", "/connect.ps1"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		connectscript.Serve(rec, req, "https://ir.example.com")
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("%s: status = %d, %d bytes", path, rec.Code, rec.Body.Len())
		}
		body := rec.Body.String()
		if path != "/connect.py" && !strings.Contains(body, "https://ir.example.com") {
			t.Fatalf("%s: origin not substituted", path)
		}
		if path == "/connect.ps1" {
			// Windows PowerShell 5.1 reads UTF-8 without BOM using the system ANSI code page.
			for i := 0; i < len(body); i++ {
				if body[i] >= 0x80 {
					t.Fatalf("/connect.ps1: non-ASCII byte 0x%02x at offset %d", body[i], i)
				}
			}
		}
	}
}

// Live end-to-end test: runs the embedded zero-dependency Python 3 script against a real Go
// remote.Hub WebSocket server and verifies hello, fs.*, run, and interactive PTY term.*.
func TestPythonAgentLive(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	dir := t.TempDir()
	agentFile := filepath.Join(dir, "agent.py")
	raw, err := connectscript.Render("agent.py", "http://127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentFile, raw, 0o700); err != nil {
		t.Fatal(err)
	}

	hub := &remote.Hub{Logf: t.Logf}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/internal/exec" || r.Header.Get("Authorization") != "Bearer test-tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		hub.Serve(w, r, "comp1", "MyBox")
	}))
	defer srv.Close()

	cfgFile := filepath.Join(dir, "cfg.json")
	cfgBytes, _ := json.Marshal(map[string]any{
		"url":   srv.URL,
		"token": "test-tok",
		"name":  "MyBox",
		"shell": true,
		"roots": []string{dir},
	})
	if err := os.WriteFile(cfgFile, cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, agentFile, "run", cfgFile)
	cmd.Env = append(os.Environ(), "HOME="+dir, "XDG_DATA_HOME=") // it keeps a folder there
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	var mc *remote.Machine
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		mc = hub.Find("comp1")
		if mc != nil {
			if hi, ok := mc.Hello(); ok && hi != nil {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	if mc == nil {
		t.Fatal("python agent did not connect")
	}
	hi, ok := mc.Hello()
	if !ok || hi.Program != "ir-script 1" || !hi.ShellOn() {
		t.Fatalf("unexpected hello: ok=%v hi=%+v", ok, hi)
	}

	// Verify fs.mkdir, fs.write, fs.stat, fs.list, fs.read.
	sub := filepath.Join(dir, "work")
	if err := mc.Mkdir(ctx, sub); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	target := filepath.Join(sub, "hello.txt")
	if err := mc.WriteFile(ctx, target, []byte("hello-script"), true); err != nil {
		t.Fatalf("write: %v", err)
	}
	st, err := mc.Stat(ctx, target)
	if err != nil || st.Type != "file" || st.Size != 12 {
		t.Fatalf("stat: %+v err=%v", st, err)
	}
	entries, err := mc.List(ctx, sub)
	if err != nil || len(entries) != 1 || entries[0].Name != "hello.txt" {
		t.Fatalf("list: %+v err=%v", entries, err)
	}
	got, err := mc.ReadFile(ctx, target, 100)
	if err != nil || string(got) != "hello-script" {
		t.Fatalf("read: %q err=%v", string(got), err)
	}

	// Verify passthrough fs.commit (new file with parent creation, conflict on existing, CAS edit, stale conflict).
	fold := folder.Computer(mc, hi)
	nested := filepath.Join(sub, "deep", "note.txt")
	if err := fold.Commit(ctx, nested, passthrough.NewFile, []byte("v1")); err != nil {
		t.Fatalf("commit new: %v", err)
	}
	if err := fold.Commit(ctx, nested, passthrough.NewFile, []byte("v1-dup")); !wire.IsCode(err, wire.CodeExists) {
		t.Fatalf("commit new duplicate: got %v, want exists", err)
	}
	v1Hash := passthrough.Hash([]byte("v1"))
	if err := fold.Commit(ctx, nested, v1Hash, []byte("v2")); err != nil {
		t.Fatalf("commit edit: %v", err)
	}
	if err := fold.Commit(ctx, nested, v1Hash, []byte("v3-stale")); !wire.IsCode(err, wire.CodeExists) {
		t.Fatalf("commit stale hash: got %v, want exists", err)
	}
	got2, err := mc.ReadFile(ctx, nested, 100)
	if err != nil || string(got2) != "v2" {
		t.Fatalf("read after commit: %q err=%v", string(got2), err)
	}

	// Verify run command execution.
	r, err := mc.Run(ctx, "", "printf hi-run", sub, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	var runBuf strings.Builder
	for {
		ev, err := r.Next(ctx)
		if err != nil {
			break
		}
		runBuf.WriteString(ev.Data)
		if ev.Exit != nil || ev.Gone {
			break
		}
	}
	if !strings.Contains(runBuf.String(), "hi-run") {
		t.Fatalf("run output = %q", runBuf.String())
	}

	// Verify real interactive PTY terminal (term.open, term.in, term.resize, term.close).
	sink := &testTermSink{out: make(chan string, 32), exit: make(chan wire.TermExit, 1)}
	if err := mc.TermOpen(ctx, wire.TermOpen{Term: "t1", Line: "/bin/sh", Cwd: sub, Cols: 80, Rows: 24}, sink); err != nil {
		t.Fatalf("term.open: %v", err)
	}
	if err := mc.TermResize(ctx, "t1", 100, 30); err != nil {
		t.Fatalf("term.resize: %v", err)
	}
	if err := mc.TermIn(ctx, "t1", []byte("echo PTY_WORKS && exit 0\n")); err != nil {
		t.Fatalf("term.in: %v", err)
	}
	var ptyOut strings.Builder
	for {
		select {
		case s := <-sink.out:
			ptyOut.WriteString(s)
		case ex := <-sink.exit:
			if ex.Code == nil || *ex.Code != 0 {
				t.Fatalf("term exit = %+v", ex)
			}
			for {
				select {
				case s := <-sink.out:
					ptyOut.WriteString(s)
				default:
					goto donePty
				}
			}
		case <-ctx.Done():
			t.Fatalf("timeout waiting for PTY exit; out=%q", ptyOut.String())
		}
	}
donePty:
	if !strings.Contains(ptyOut.String(), "PTY_WORKS") {
		t.Fatalf("PTY output missing marker: %q", ptyOut.String())
	}
}

type testTermSink struct {
	out  chan string
	exit chan wire.TermExit
}

func (s *testTermSink) Out(_ int64, data []byte) { s.out <- string(data) }
func (s *testTermSink) Exit(e wire.TermExit)     { s.exit <- e }

// Pairing errors (expired/used join code, unreachable server) exit with a clear message and no Python traceback.
func TestPythonAgentPairErrors(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	dir := t.TempDir()
	agentFile := filepath.Join(dir, "agent.py")
	raw, err := connectscript.Render("agent.py", "http://127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentFile, raw, 0o700); err != nil {
		t.Fatal(err)
	}

	respBody := `{"code":"bad_code","message":"the join code is used, expired or not one"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(respBody))
	}))
	defer srv.Close()

	cmd := exec.Command(py, agentFile, "pair", srv.URL, "EXPIREDCODE")
	cmd.Env = append(os.Environ(), "HOME="+dir, "XDG_DATA_HOME=")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected non-zero exit for bad_code, got output: %s", out)
	}
	s := string(out)
	if !strings.Contains(s, "接入码无效、已使用或已过期") || strings.Contains(s, "Traceback") {
		t.Fatalf("unexpected bad_code output: %s", s)
	}

	// 403 too_many_pending must NOT be misclassified as bad_code.
	respBody = `{"code":"too_many_pending","message":"too many pending"}`
	cmdPending := exec.Command(py, agentFile, "pair", srv.URL, "ANYCODE")
	cmdPending.Env = append(os.Environ(), "HOME="+dir, "XDG_DATA_HOME=")
	outPending, err := cmdPending.CombinedOutput()
	if err == nil {
		t.Fatalf("expected non-zero exit for too_many_pending, got output: %s", outPending)
	}
	if !strings.Contains(string(outPending), "待确认的配对请求过多") || strings.Contains(string(outPending), "Traceback") {
		t.Fatalf("unexpected too_many_pending output: %s", outPending)
	}

	// Closed server -> clean network error, no traceback.
	srv.Close()
	cmd2 := exec.Command(py, agentFile, "pair", srv.URL, "ANYCODE")
	cmd2.Env = append(os.Environ(), "HOME="+dir, "XDG_DATA_HOME=")
	out2, err := cmd2.CombinedOutput()
	if err == nil {
		t.Fatalf("expected non-zero exit for unreachable server, got output: %s", out2)
	}
	s2 := string(out2)
	if !strings.Contains(s2, "无法连接到服务器") || strings.Contains(s2, "Traceback") {
		t.Fatalf("unexpected network error output: %s", s2)
	}
}
