//go:build windows

package handoff

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The helper is this test binary run again: generation 0 listens on a TCP address and a unix socket,
// and serves "gen 0" on both; on "restart" it starts the next generation with its sockets (Spawn) and
// ends; that one takes them (Adopt), then serves "gen 1", and so on till "quit".
func TestMain(m *testing.M) {
	Adopt()
	if os.Getenv("HANDOFF_HELPER") != "" {
		helper()
		return
	}
	os.Exit(m.Run())
}

func helper() {
	gen, _ := strconv.Atoi(os.Getenv("HANDOFF_GEN"))
	tcp, unix := Take("tcp"), Take("unix")
	var err error
	if tcp == nil {
		if gen > 0 {
			fmt.Fprintln(os.Stderr, "the address not handed over to generation", gen)
			os.Exit(3)
		}
		if tcp, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			os.Exit(3)
		}
		fmt.Println(tcp.Addr())
	}
	if unix == nil { // as the daemon does (server.ListenMode)
		sock := os.Getenv("HANDOFF_HELPER")
		_ = os.Remove(sock)
		if unix, err = net.Listen("unix", sock); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
	}
	socks := []Socket{{"tcp", Keep(tcp)}, {"unix", Keep(unix)}}
	restart := make(chan struct{}, 1)
	for _, s := range socks {
		go func() {
			for {
				c, err := s.L.Accept()
				if err != nil {
					return
				}
				go func() {
					defer c.Close()
					line, _ := bufio.NewReader(c).ReadString('\n')
					switch line {
					case "restart\n":
						select {
						case restart <- struct{}{}:
						default:
						}
					case "quit\n":
						os.Exit(0)
					default:
						fmt.Fprintf(c, "gen %d\n", gen)
					}
				}()
			}
		}()
	}
	<-restart
	exe, _ := os.Executable()
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "HANDOFF_GEN="+strconv.Itoa(gen+1))
	cmd.Stderr = os.Stderr
	started, err := Spawn(cmd, socks)
	if !started || err != nil {
		fmt.Fprintln(os.Stderr, "spawn:", started, err)
		os.Exit(4)
	}
	os.Exit(0)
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

// The daemon restarted again and again, each on the sockets of the one before: never refused on its
// address, and there on both each time.
func TestSpawnKeepsTheSockets(t *testing.T) {
	exe, _ := os.Executable()
	cmd := exec.Command(exe, "-test.run=^$")
	dir, err := os.MkdirTemp("", "ho") // short: a socket's path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "s")
	cmd.Env = append(os.Environ(), "HANDOFF_HELPER="+sock)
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
	defer ask("tcp", addr, "quit")
	for gen := range 8 {
		want := fmt.Sprint("gen ", gen)
		end := time.Now().Add(20 * time.Second)
		for {
			got, err := ask("tcp", addr, "hi")
			if err != nil {
				t.Fatalf("handing over to %s: %v", want, err)
			}
			if got == want {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("still %s, not %s", got, want)
			}
		}
		for got := ""; got != want; time.Sleep(10 * time.Millisecond) {
			if got, err = ask("unix", sock, "hi"); got != want && time.Now().After(end) {
				t.Fatalf("on the unix socket: %q, not %s: %v", got, want, err)
			}
		}
		if c, err := net.Dial("tcp", addr); err == nil {
			io.WriteString(c, "restart\n")
			c.Close()
		}
	}
}
