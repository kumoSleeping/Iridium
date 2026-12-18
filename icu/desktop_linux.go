//go:build linux

package icu

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/jezek/xgb"
)

// The session variables icu reads, taken together from one place.
var desktopKeys = []string{
	"DISPLAY", "XAUTHORITY", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR",
	"DBUS_SESSION_BUS_ADDRESS", "AT_SPI_BUS_ADDRESS", "HYPRLAND_INSTANCE_SIGNATURE", "SWAYSOCK",
}

// desktopEnv is this host's desktop session: the process's own when it runs
// in one, else the desktop another process of the same account runs (a VNC
// desktop beside the Iridium service). Looked up on every call, so a desktop
// started later is found. Other accounts' displays are never read.
func desktopEnv() map[string]string {
	own := map[string]string{}
	for _, k := range desktopKeys {
		own[k] = os.Getenv(k)
	}
	if own["DISPLAY"] != "" || own["WAYLAND_DISPLAY"] != "" {
		return own
	}
	if found := findDesktop("/proc", os.Getuid()); found != nil {
		return found
	}
	return own
}

func hostEnv(key string) string { return desktopEnv()[key] }

// findDesktop picks, among the account's processes that run inside a desktop
// (XDG_CURRENT_DESKTOP and a display that is still there), the display most
// of them share, and returns that session's variables.
func findDesktop(proc string, uid int) map[string]string {
	entries, err := os.ReadDir(proc)
	if err != nil {
		return nil
	}
	count := map[string]int{}
	first := map[string]map[string]string{}
	best := ""
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		dir := filepath.Join(proc, e.Name())
		if fi, err := os.Stat(dir); err != nil || int(fi.Sys().(*syscall.Stat_t).Uid) != uid {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, "environ"))
		if err != nil {
			continue
		}
		env := map[string]string{}
		for _, kv := range bytes.Split(raw, []byte{0}) {
			if k, v, ok := strings.Cut(string(kv), "="); ok {
				env[k] = v
			}
		}
		if env["XDG_CURRENT_DESKTOP"] == "" || !displayAlive(env) {
			continue
		}
		key := env["DISPLAY"] + "\x00" + env["WAYLAND_DISPLAY"]
		if count[key] == 0 {
			vars := map[string]string{}
			for _, k := range desktopKeys {
				vars[k] = env[k]
			}
			first[key] = vars
		}
		count[key]++
		if best == "" || count[key] > count[best] {
			best = key
		}
	}
	return first[best]
}

func displayAlive(env map[string]string) bool {
	if w := env["WAYLAND_DISPLAY"]; w != "" {
		sock := w
		if !filepath.IsAbs(sock) {
			sock = filepath.Join(env["XDG_RUNTIME_DIR"], w)
		}
		if _, err := os.Stat(sock); err == nil {
			return true
		}
	}
	if n, ok := localDisplay(env["DISPLAY"]); ok {
		_, err := os.Stat("/tmp/.X11-unix/X" + n)
		return err == nil
	}
	return env["DISPLAY"] != ""
}

// localDisplay is the number of a local display like ":2" or ":2.0".
func localDisplay(d string) (string, bool) {
	rest, ok := strings.CutPrefix(d, ":")
	if !ok {
		rest, ok = strings.CutPrefix(d, "unix:")
	}
	n, _, _ := strings.Cut(rest, ".")
	if _, err := strconv.Atoi(n); !ok || err != nil {
		return "", false
	}
	return n, true
}

// dialX connects to the session's X display with its own authority file,
// which need not be this process's.
func dialX(env map[string]string) (*xgb.Conn, error) {
	n, ok := localDisplay(env["DISPLAY"])
	if !ok || env["XAUTHORITY"] == "" {
		return xgb.NewConnDisplay(env["DISPLAY"])
	}
	cookie, err := xauthCookie(env["XAUTHORITY"], n)
	if err != nil {
		return nil, err
	}
	conn, err := net.Dial("unix", "/tmp/.X11-unix/X"+n)
	if err != nil {
		return nil, err
	}
	c, err := xgb.NewConnNetWithCookieHex(conn, cookie)
	if err != nil {
		conn.Close()
	}
	return c, err
}

// xauthCookie reads the MIT-MAGIC-COOKIE-1 of display number n from an
// Xauthority file: family, address, number, name and data, each a
// big-endian length and its bytes.
func xauthCookie(path, n string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	r := bytes.NewReader(raw)
	field := func() ([]byte, error) {
		var l uint16
		if err := binary.Read(r, binary.BigEndian, &l); err != nil {
			return nil, err
		}
		b := make([]byte, l)
		_, err := io.ReadFull(r, b)
		return b, err
	}
	for {
		var family uint16
		if err := binary.Read(r, binary.BigEndian, &family); err != nil {
			return "", errors.New("no cookie for display :" + n + " in " + path)
		}
		var f [4][]byte
		for i := range f {
			if f[i], err = field(); err != nil {
				return "", err
			}
		}
		if (string(f[1]) == n || len(f[1]) == 0) && string(f[2]) == "MIT-MAGIC-COOKIE-1" {
			return hex.EncodeToString(f[3]), nil
		}
	}
}
