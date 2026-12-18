// Package iraddr is another Iridium's address as this machine keeps it: the base URL from what a
// person typed, the key that names it in file names, and the directory where what is kept of
// each (an ir login's TOKEN, revive's state) lives.
package iraddr

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Address is the Iridium's base URL from what a person typed: a URL, or a host (https, http for
// a loopback one).
func Address(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "://") {
		host := s
		if h, _, err := net.SplitHostPort(s); err == nil {
			host = h
		}
		if i := strings.IndexByte(host, '/'); i >= 0 {
			host = host[:i]
		}
		scheme := "https://"
		if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
			scheme = "http://"
		}
		s = scheme + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return "", fmt.Errorf("not an address: %q", s)
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

// BaseDir is where what this machine keeps of other Iridiums lives. The directory's name is the
// one it has had since the first joins (iridium-join): logins kept there stay.
func BaseDir() (string, error) {
	switch runtime.GOOS {
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "iridium", "join"), nil
		}
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "Application Support", "iridium-join"), nil
	}
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "iridium-join"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "iridium-join"), nil
}

var unsafeKey = regexp.MustCompile(`[^a-z0-9.-]+`)

// Key names the Iridium at address in file names: its host and port.
func Key(address string) string {
	u, _ := url.Parse(address)
	return strings.Trim(unsafeKey.ReplaceAllString(strings.ToLower(u.Host), "-"), "-.")
}
