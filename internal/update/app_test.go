package update

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestAppPlatform(t *testing.T) {
	for name, want := range map[string]string{"iridium-app-darwin-arm64.zip": "darwin-arm64", "iridium-app-darwin-amd64.zip": "darwin-amd64", "iridium-darwin-arm64.tar.gz": "", "iridium-app-darwin.zip": "", "iridium-app-darwin-arm64.tar.gz": ""} {
		if got, ok := appPlatform(name); got != want || ok != (want != "") {
			t.Errorf("%s: %q %v", name, got, ok)
		}
	}
}

// zipApp is an app's zip as scripts/app-bundle.sh makes it: Iridium.app/Contents/..., files.
func zipApp(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, body := range files {
		h := &zip.FileHeader{Name: "Iridium.app/Contents/" + name, Method: zip.Deflate}
		h.SetMode(0o644)
		if name == "MacOS/iridium" {
			h.SetMode(0o755)
		}
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	z.Close()
	return buf.Bytes()
}

// appAt is an app at dir with files, its binary's path.
func appAt(t *testing.T, dir string, files map[string]string) string {
	for name, body := range files {
		p := filepath.Join(dir, "Iridium.app", "Contents", filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "Iridium.app", "Contents", "MacOS", "iridium")
}

func read(p string) string { b, _ := os.ReadFile(p); return string(b) }

// A Mac's app updates to the files its release signed, never signed again (kumo #379): the binary
// put in place as any is, then the Info.plist, the signature and the resources; nothing left
// staged. The zip is taken over the archive and its patches.
func TestGitHubApp(t *testing.T) {
	was, wasCache := appsHere, cacheDir
	appsHere = true
	cache := t.TempDir()
	cacheDir = func() (string, error) { return cache, nil }
	t.Cleanup(func() { appsHere, cacheDir = was, wasCache })
	dir := t.TempDir()
	exe := appAt(t, dir, map[string]string{"MacOS/iridium": "old", "MacOS/iridium.prev": "kept there before", "Info.plist": "plist old", "_CodeSignature/CodeResources": "seal old", "Resources/icon.icns": "icon old", "Resources/gone": "x"})
	app := zipApp(t, map[string]string{"MacOS/iridium": string(script("v1.3.0")), "Info.plist": "plist new", "_CodeSignature/CodeResources": "seal new", "Resources/icon.icns": "icon new"})
	archive := tarGz(t, "iridium", []byte("#!/bin/sh\necho iridium v1.3.0\n# the archive\n"))
	appName, name := "iridium-app-"+platform()+".zip", "iridium-"+platform()+".tar.gz"
	var srv *httptest.Server
	latest := func() string {
		return fmt.Sprintf(`{"tag_name":"v1.3.0","body":"notes","assets":[
				{"name":"%s","browser_download_url":"%s/dl/%s","size":%d},
				{"name":"%s","browser_download_url":"%s/dl/%s","size":%d},
				{"name":"SHA256SUMS","browser_download_url":"%s/dl/SHA256SUMS","size":1}]}`,
			name, srv.URL, name, len(archive), appName, srv.URL, appName, len(app), srv.URL)
	}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/releases":
			fmt.Fprint(w, "["+latest()+"]")
		case "/repos/o/r/releases/latest":
			fmt.Fprint(w, latest())
		case "/dl/SHA256SUMS":
			fmt.Fprintf(w, "%s  %s\n%s  %s\n", sum(archive), name, sum(app), appName)
		case "/dl/" + name:
			w.Write(archive)
		case "/dl/" + appName:
			w.Write(app)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	u := New(Options{Source: "github:o/r", GitHubAPI: srv.URL, Current: "v1.2.0", Exe: exe, Logf: t.Logf})
	if st, err := u.Apply(context.Background(), false); err != nil || st.Phase != "restarting" {
		t.Fatalf("apply: %+v %v", st, err)
	}
	contents := filepath.Dir(filepath.Dir(exe))
	for p, want := range map[string]string{exe: string(script("v1.3.0")), "Info.plist": "plist new", "_CodeSignature/CodeResources": "seal new", "Resources/icon.icns": "icon new", "Resources/gone": ""} {
		if !filepath.IsAbs(p) {
			p = filepath.Join(contents, filepath.FromSlash(p))
		}
		if got := read(p); got != want {
			t.Errorf("%s: %q, not %q", p, got, want)
		}
	}
	if read(Prev(exe)) != "old" {
		t.Errorf("prev: %q", read(Prev(exe)))
	}
	// Put back (a beta's trial failed): the binary before and the files it was signed with.
	if err := rollBack(exe); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{exe: "old", "Info.plist": "plist old", "_CodeSignature/CodeResources": "seal old", "Resources/icon.icns": "icon old"} {
		if !filepath.IsAbs(p) {
			p = filepath.Join(contents, filepath.FromSlash(p))
		}
		if got := read(p); got != want {
			t.Errorf("put back, %s: %q, not %q", p, got, want)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(cache, "Iridium", "update", staging+"*")); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
	// In the app's MacOS, the binary alone: nothing the release's signature does not cover.
	if ents, _ := os.ReadDir(filepath.Dir(exe)); len(ents) != 1 {
		t.Fatalf("MacOS has %v", ents)
	}
	if left, _ := filepath.Glob(filepath.Join(contents, "*.old")); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
}

// A zip with a name outside its app is refused.
func TestUnzipAppOutside(t *testing.T) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	w, _ := z.Create("Iridium.app/../../evil")
	w.Write([]byte("x"))
	z.Close()
	dir := t.TempDir()
	p := filepath.Join(dir, "a.zip")
	os.WriteFile(p, buf.Bytes(), 0o644)
	if _, err := unzipApp(p, filepath.Join(dir, "out")); err == nil {
		t.Fatal("unpacked")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "evil")); err == nil {
		t.Fatal("written outside")
	}
}

func TestDaemonSymlinkToAppUpdatesStandaloneWithoutTouchingBundle(t *testing.T) {
	was, wasCache := appsHere, cacheDir
	appsHere = true
	cache := t.TempDir()
	cacheDir = func() (string, error) { return cache, nil }
	t.Cleanup(func() { appsHere, cacheDir = was, wasCache })

	dir := t.TempDir()
	bundleExe := appAt(t, dir, map[string]string{
		"MacOS/iridium":                "bundle-old",
		"Info.plist":                   "plist-untouched",
		"_CodeSignature/CodeResources": "seal-untouched",
	})
	optDir := filepath.Join(dir, ".local", "opt", "iridium")
	if err := os.MkdirAll(optDir, 0o755); err != nil {
		t.Fatal(err)
	}
	optExe := filepath.Join(optDir, binName)
	if err := os.Symlink(bundleExe, optExe); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	// Also verify ~/.local/bin/ir -> ~/.local/opt/iridium/iridium -> Iridium.app stops at optExe!
	binDir := filepath.Join(dir, ".local", "bin")
	_ = os.MkdirAll(binDir, 0o755)
	irLink := filepath.Join(binDir, "ir")
	_ = os.Symlink(optExe, irLink)
	if got, err := resolveExe(irLink); err != nil || got != optExe {
		t.Fatalf("resolveExe(%q) = %q, %v; want %q", irLink, got, err, optExe)
	}

	app := zipApp(t, map[string]string{
		"MacOS/iridium":                string(script("v1.3.0")),
		"Info.plist":                   "plist-mutated",
		"_CodeSignature/CodeResources": "seal-mutated",
	})
	archiveBytes := []byte("#!/bin/sh\necho iridium v1.3.0\n# standalone-daemon\n")
	archive := tarGz(t, "iridium", archiveBytes)
	appName, name := "iridium-app-"+platform()+".zip", "iridium-"+platform()+".tar.gz"
	var srv *httptest.Server
	latest := func() string {
		return fmt.Sprintf(`{"tag_name":"v1.3.0","body":"notes","assets":[
				{"name":"%s","browser_download_url":"%s/dl/%s","size":%d},
				{"name":"%s","browser_download_url":"%s/dl/%s","size":%d},
				{"name":"SHA256SUMS","browser_download_url":"%s/dl/SHA256SUMS","size":1}]}`,
			name, srv.URL, name, len(archive), appName, srv.URL, appName, len(app), srv.URL)
	}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/releases":
			fmt.Fprint(w, "["+latest()+"]")
		case "/repos/o/r/releases/latest":
			fmt.Fprint(w, latest())
		case "/dl/SHA256SUMS":
			fmt.Fprintf(w, "%s  %s\n%s  %s\n", sum(archive), name, sum(app), appName)
		case "/dl/" + name:
			w.Write(archive)
		case "/dl/" + appName:
			t.Errorf("daemon update downloaded .app zip instead of standalone archive")
			w.Write(app)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	u := New(Options{Source: "github:o/r", GitHubAPI: srv.URL, Current: "v1.2.0", Exe: optExe, Logf: t.Logf})
	if st, err := u.Apply(context.Background(), false); err != nil || st.Phase != "restarting" {
		t.Fatalf("apply: %+v %v", st, err)
	}

	// optExe must now be a standalone regular file (symlink broken atomically), and Prev(optExe) a regular backup file.
	if fi, err := os.Lstat(optExe); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("optExe is still a symlink or missing: mode=%v err=%v", fi.Mode(), err)
	}
	if got := read(optExe); got != string(archiveBytes) {
		t.Fatalf("optExe = %q, want standalone archive binary", got)
	}
	if fi, err := os.Lstat(Prev(optExe)); err != nil || fi.Mode()&os.ModeSymlink != 0 || read(Prev(optExe)) != "bundle-old" {
		t.Fatalf("Prev(optExe) should be a standalone regular copy of bundle-old")
	}

	// Iridium.app must remain 100% untouched!
	contents := filepath.Dir(filepath.Dir(bundleExe))
	if read(bundleExe) != "bundle-old" || read(filepath.Join(contents, "Info.plist")) != "plist-untouched" || read(filepath.Join(contents, "_CodeSignature", "CodeResources")) != "seal-untouched" {
		t.Fatalf("Iridium.app bundle was mutated during daemon update!")
	}
}
