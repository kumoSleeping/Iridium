//go:build !windows

package handoff

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The helper is this test binary run again: generation 0 listens, serves "gen 0", and on
// "restart" execs itself with its sockets; generation 1 takes them, waits a while (a store being
// opened), then serves "gen 1".
func TestMain(m *testing.M) {
	if os.Getenv("HANDOFF_HELPER") != "" {
		helper()
		return
	}
	os.Exit(m.Run())
}

func helper() {
	tcp := Take("tcp")
	sock := Take("unix")
	gen := "1"
	if tcp == nil {
		gen = "0"
		var err error
		if tcp, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			os.Exit(3)
		}
		if sock, err = net.Listen("unix", os.Getenv("HANDOFF_SOCK")); err != nil {
			os.Exit(3)
		}
		fmt.Println(tcp.Addr())
	} else {
		time.Sleep(500 * time.Millisecond)
	}
	kt, ku := Keep(tcp), Keep(sock)
	restart := make(chan struct{}, 1)
	serve := func(l net.Listener) {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadString('\n')
				if line == "restart\n" {
					select {
					case restart <- struct{}{}:
					default:
					}
					return
				}
				fmt.Fprintf(c, "gen %s\n", gen)
			}()
		}
	}
	go serve(kt)
	go serve(ku)
	<-restart
	exe, _ := os.Executable()
	err := Exec([]Socket{{"tcp", kt}, {"unix", ku}}, []string{exe, "-test.run=^$"}, os.Environ())
	fmt.Fprintln(os.Stderr, "exec:", err)
	os.Exit(4)
}

func ask(network, addr, msg string) (string, error) {
	c, err := net.DialTimeout(network, addr, 5*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(c, msg+"\n")
	b, err := bufio.NewReader(c).ReadString('\n')
	return strings.TrimSpace(b), err
}

func TestExecKeepsTheSockets(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s")
	exe, _ := os.Executable()
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "HANDOFF_HELPER=1", "HANDOFF_SOCK="+sock)
	cmd.Stderr = os.Stderr
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	addr = strings.TrimSpace(addr)
	if got, err := ask("tcp", addr, "hi"); got != "gen 0" {
		t.Fatalf("before: %q %v", got, err)
	}
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(c, "restart\n")
	c.Close()
	// Asked while the new image is not accepting yet: they wait, and the new one answers.
	start := time.Now()
	for i := 0; i < 5; i++ {
		got, err := ask("tcp", addr, "hi")
		if err != nil {
			t.Fatalf("tcp #%d during the restart: %v", i, err)
		}
		if got == "gen 1" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got, err := ask("unix", sock, "hi"); got != "gen 1" || err != nil {
		t.Fatalf("unix after: %q %v", got, err)
	}
	if got, err := ask("tcp", addr, "hi"); got != "gen 1" {
		t.Fatalf("tcp after: %q %v", got, err)
	}
	t.Logf("handed over in %v", time.Since(start).Round(time.Millisecond))
}

func TestKeptCloseLeavesTheSocket(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	k := Keep(l)
	done := make(chan error, 1)
	go func() {
		_, err := k.Accept()
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	k.Close()
	if err := <-done; err != net.ErrClosed {
		t.Fatalf("Accept after Close: %v", err)
	}
	// Still listening: a connection is queued, not refused.
	c, err := net.DialTimeout("tcp", l.Addr().String(), time.Second)
	if err != nil {
		t.Fatalf("dial after Close: %v", err)
	}
	c.Close()
	k.Release()
	if c, err := net.DialTimeout("tcp", l.Addr().String(), time.Second); err == nil {
		c.Close()
		t.Fatal("dial after Release worked")
	}
}
