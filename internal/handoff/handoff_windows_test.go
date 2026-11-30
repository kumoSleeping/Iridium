//go:build windows

package handoff

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The helper is this test binary run again: generation 0 listens and serves "gen 0"; on
// "restart" it starts generation 1 with its socket (Spawn) and ends; generation 1 takes it
// (Adopt), waits a while (a store being opened), then serves "gen 1" till "quit".
func TestMain(m *testing.M) {
	Adopt()
	if os.Getenv("HANDOFF_HELPER") != "" {
		helper()
		return
	}
	os.Exit(m.Run())
}

func helper() {
	tcp := Take("tcp")
	gen := "1"
	if tcp == nil {
		gen = "0"
		var err error
		if tcp, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			os.Exit(3)
		}
		fmt.Println(tcp.Addr())
	} else {
		time.Sleep(500 * time.Millisecond)
	}
	kt := Keep(tcp)
	restart := make(chan struct{}, 1)
	go func() {
		for {
			c, err := kt.Accept()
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
					fmt.Fprintf(c, "gen %s\n", gen)
				}
			}()
		}
	}()
	<-restart
	exe, _ := os.Executable()
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = os.Environ()
	started, err := Spawn(cmd, []Socket{{"tcp", kt}})
	if !started || err != nil {
		fmt.Fprintln(os.Stderr, "spawn:", started, err)
		os.Exit(4)
	}
	os.Exit(0)
}

func ask(addr, msg string) (string, error) {
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(c, msg+"\n")
	b, err := bufio.NewReader(c).ReadString('\n')
	return strings.TrimSpace(b), err
}

func TestSpawnKeepsTheSocket(t *testing.T) {
	exe, _ := os.Executable()
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "HANDOFF_HELPER=1")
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
	defer ask(addr, "quit")
	if got, err := ask(addr, "hi"); got != "gen 0" {
		t.Fatalf("before: %q %v", got, err)
	}
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(c, "restart\n")
	c.Close()
	start := time.Now()
	for i := 0; ; i++ {
		got, err := ask(addr, "hi")
		if err != nil {
			t.Fatalf("#%d during the handover: %v", i, err)
		}
		if got == "gen 1" {
			break
		}
		if time.Since(start) > 10*time.Second {
			t.Fatal("still gen 0")
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Logf("handed over in %v", time.Since(start).Round(time.Millisecond))
}
