package public

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The test binary is also a fake cloudflared, through a link of that name.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "cloudflared" {
		os.Exit(fakeCloudflared(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeCloudflared does what ir public asks of cloudflared, in $FAKE_CF_STATE, logging each call
// to $FAKE_CF_STATE/calls. $FAKE_CF_DNS_EXISTS: the host has a record already.
func fakeCloudflared(args []string) int {
	state := os.Getenv("FAKE_CF_STATE")
	if f, err := os.OpenFile(filepath.Join(state, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintln(f, strings.Join(args, " "))
		f.Close()
	}
	flag := func(name string) string {
		for i, a := range args {
			if a == name && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	has := func(name string) bool { return slices.Contains(args, name) }
	last := args[len(args)-1]
	tunnels := map[string]string{} // name → id
	tf := filepath.Join(state, "tunnels.json")
	if b, err := os.ReadFile(tf); err == nil {
		json.Unmarshal(b, &tunnels)
	}
	save := func() { b, _ := json.Marshal(tunnels); os.WriteFile(tf, b, 0o600) }
	needCert := func() bool {
		if _, err := os.Stat(flag("--origincert")); err != nil {
			fmt.Fprintln(os.Stderr, "Cannot determine default origin certificate path")
			return false
		}
		return true
	}
	switch {
	case has("--version"):
		fmt.Println("cloudflared version 2026.10.0 (fake)")
	case has("login"):
		fmt.Println("Please open the following URL and log in with your Cloudflare account:\n\nhttps://dash.cloudflare.com/argotunnel?aud=&callback=https%3A%2F%2Flogin.cloudflareaccess.org%2Ffake")
		dir := filepath.Join(os.Getenv("HOME"), ".cloudflared")
		os.MkdirAll(dir, 0o700)
		tok, _ := json.Marshal(map[string]string{"zoneID": "z1", "accountID": "a1", "apiToken": "cert-api-token"})
		os.WriteFile(filepath.Join(dir, "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: tok}), 0o600)
	case has("create"):
		if !needCert() {
			return 1
		}
		if _, ok := tunnels[last]; ok {
			fmt.Fprintln(os.Stderr, "failed to create tunnel: Create Tunnel API call failed: tunnel with name already exists")
			return 1
		}
		id := fmt.Sprintf("0000000%d-0000-4000-8000-000000000000", len(tunnels)+1)
		tunnels[last] = id
		save()
		os.WriteFile(flag("--credentials-file"), []byte(`{"AccountTag":"a1","TunnelID":"`+id+`","TunnelSecret":"c2VjcmV0"}`), 0o400)
		fmt.Printf(`{"id":"%s","name":"%s","created_at":"2026-11-05T00:00:00Z","connections":[]}`+"\n", id, last)
	case has("list"):
		if !needCert() {
			return 1
		}
		fmt.Printf(`[{"id":"%s","name":"%s"}]`+"\n", tunnels[flag("--name")], flag("--name"))
	case has("token"):
		os.WriteFile(flag("--cred-file"), []byte(`{"TunnelID":"`+last+`"}`), 0o400)
	case has("route"):
		if !needCert() {
			return 1
		}
		if os.Getenv("FAKE_CF_DNS_EXISTS") != "" && !has("--overwrite-dns") {
			fmt.Fprintf(os.Stderr, "Failed to add route: code: 1003, reason: Failed to create record %s with err An A, AAAA, or CNAME record with that host already exists.\n", last)
			return 1
		}
		fmt.Printf("Added CNAME %s which will route to this tunnel tunnelID=%s\n", last, args[len(args)-2])
	case has("validate"):
		b, err := os.ReadFile(flag("--config"))
		if err != nil || !strings.Contains(string(b), "service: http_status:404") {
			fmt.Fprintln(os.Stderr, "Validation failed")
			return 1
		}
		fmt.Println("OK")
	case has("delete"):
		for n, id := range tunnels {
			if id == last {
				delete(tunnels, n)
			}
		}
		save()
	default:
		fmt.Fprintln(os.Stderr, "fake cloudflared: what is", args)
		return 2
	}
	return 0
}

// rig: the fake cloudflared in bin, Cloudflare's API and the public host served by one fake.
type rig struct {
	t       *testing.T
	o       Options
	out     *bytes.Buffer
	answers []string
	asked   []string
	units   [][]string
	state   string
	home    string
	health  int // health checks so far
}

func newRig(t *testing.T) *rig {
	root := t.TempDir()
	r := &rig{t: t, out: &bytes.Buffer{}, state: filepath.Join(root, "fake"), home: filepath.Join(root, "home")}
	os.MkdirAll(r.state, 0o700)
	os.MkdirAll(r.home, 0o700)
	t.Setenv("FAKE_CF_STATE", r.state)
	bin := filepath.Join(root, "bin")
	os.MkdirAll(bin, 0o755)
	if err := os.Symlink(os.Args[0], filepath.Join(bin, "cloudflared")); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		host := req.Header.Get("X-Test-Host")
		switch {
		case host == "api.cloudflare.com" && req.URL.Path == "/client/v4/zones/z1":
			if req.Header.Get("Authorization") != "Bearer cert-api-token" {
				http.Error(w, "no", 403)
				return
			}
			fmt.Fprint(w, `{"success":true,"result":{"id":"z1","name":"Example.com"}}`)
		case req.URL.Path == "/_ir/health" && strings.HasSuffix(host, ".example.com"):
			mu.Lock()
			r.health++
			n := r.health
			mu.Unlock()
			if n < 3 { // DNS takes a moment
				http.Error(w, "origin unreachable", 530)
				return
			}
			fmt.Fprint(w, `{"ok":true}`)
		default:
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(srv.Close)
	target, _ := url.Parse(srv.URL)
	client := &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		req = req.Clone(req.Context())
		req.Header.Set("X-Test-Host", req.URL.Hostname())
		req.URL.Scheme, req.URL.Host = target.Scheme, target.Host
		return http.DefaultTransport.RoundTrip(req)
	})}
	r.o = Options{
		Dir: filepath.Join(root, "state", "cloudflared"), BinDir: bin, Path: filepath.Join(root, "nothing"),
		UnitDir: filepath.Join(root, "config", "systemd", "user"), Unit: "iridium-test-cloudflared",
		Port: 7810, Machine: "Kumo2.local", Home: r.home, HTTP: client,
		Systemctl: func(_ context.Context, args ...string) error { r.units = append(r.units, args); return nil },
		Ask: func(q, def string) (string, error) {
			r.asked = append(r.asked, q)
			if len(r.answers) == 0 {
				return def, nil
			}
			a := r.answers[0]
			r.answers = r.answers[1:]
			return a, nil
		},
		Out: r.out, HealthWait: 5 * time.Second, HealthEvery: 10 * time.Millisecond,
	}
	return r
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func (r *rig) calls() string { b, _ := os.ReadFile(filepath.Join(r.state, "calls")); return string(b) }

func TestDownload(t *testing.T) {
	bin := []byte("#!/bin/sh\necho 'cloudflared version 2026.10.0 (built 2026-10-05)'\n")
	sum := sha256.Sum256(bin)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	notes := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/cloudflare/cloudflared/releases/latest":
			json.NewEncoder(w).Encode(map[string]any{"tag_name": "2026.10.0", "body": notes, "assets": []any{
				map[string]any{"name": AssetName(), "browser_download_url": "http://" + r.Host + "/dl", "digest": digest},
				map[string]any{"name": "cloudflared-windows-amd64.exe", "browser_download_url": "http://" + r.Host + "/no"},
			}})
		case "/dl":
			w.Write(bin)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	o := Options{BinDir: filepath.Join(dir, "bin"), Path: filepath.Join(dir, "none"), GitHub: srv.URL, Out: &bytes.Buffer{}}
	o.defaults()
	// A wrong digest: nothing installed.
	digest = "sha256:" + strings.Repeat("ab", 32)
	if _, err := o.cloudflared(context.Background()); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("bad digest: %v", err)
	}
	if left, _ := os.ReadDir(o.BinDir); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
	// No digest, no checksum in the notes: not downloaded.
	digest = ""
	if _, err := o.cloudflared(context.Background()); err == nil || !strings.Contains(err.Error(), "no sha256") {
		t.Fatalf("nothing to check: %v", err)
	}
	// The checksum the notes list.
	notes = "SHA256 Checksums:\n```\n" + AssetName() + ": " + hex.EncodeToString(sum[:]) + "\ncloudflared-windows-amd64.exe: " + strings.Repeat("0", 64) + "\n```"
	p, err := o.cloudflared(context.Background())
	if err != nil || p != filepath.Join(o.BinDir, "cloudflared") {
		t.Fatalf("download: %q %v", p, err)
	}
	// Found there the next time, without a download.
	srv.Close()
	if p2, err := o.cloudflared(context.Background()); err != nil || p2 != p {
		t.Fatalf("found: %q %v", p2, err)
	}
}

func TestNames(t *testing.T) {
	for in, want := range map[string]string{"kumo2": "iridium-kumo2", "Kumo2.local": "iridium-kumo2-local", "x_y": "iridium-x-y", "": "iridium-host", "--": "iridium-host"} {
		if got := TunnelName(in); got != want {
			t.Errorf("TunnelName(%q) = %q", in, got)
		}
	}
}

func TestCreateOutputWithTrailingWarning(t *testing.T) {
	out := "{\n  \"id\": \"b72f90f6-7388-4192-8273-1e1654461c68\",\n  \"name\": \"iridium-x\",\n  \"token\": \"eyJhIjoiNTBmNGM1MGY1Y2YzMjY2Yzg5MWRkOTgyNzdhYzNkNzIiLCJ0IjoiYjcy\"\n}\n{\"level\":\"warn\",\"message\":\"Your version 2026.10.0 is outdated.\"}\n"
	var v struct {
		ID string `json:"id"`
	}
	if err := decodeFirst(out, &v); err != nil || v.ID != "b72f90f6-7388-4192-8273-1e1654461c68" {
		t.Fatalf("decodeFirst = %q, %v", v.ID, err)
	}
	c := clean(out)
	if strings.Contains(c, "eyJhIjoi") {
		t.Fatalf("token not hidden: %s", c)
	}
	if !strings.Contains(c, "b72f90f6-7388-4192-8273-1e1654461c68") {
		t.Fatalf("tunnel id hidden too: %s", c)
	}
}
