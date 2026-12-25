package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
)

// A request raised in another Iridium's settings is waited for there.
func TestWaitFarNeed(t *testing.T) {
	t.Parallel()
	const at = "/v1/internal/nodes/Bee/settings/"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "PUT " + at + "secrets/KEY":
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.Pending{Need: api.Need{ID: "n1", Kind: api.NeedSecretSet}})
		case "GET " + at + "needs/n1":
			_ = json.NewEncoder(w).Encode(api.NeedState{ID: "n1", Kind: api.NeedSecretSet, State: "allowed"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	hc := srv.Client()
	orig := hc.Transport
	hc.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		clone := req.Clone(req.Context())
		clone.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		return orig.RoundTrip(clone)
	})
	var out, errBuf bytes.Buffer
	if code := RunAt([]string{"api", "PUT", "internal/nodes/Bee/settings/secrets/KEY", "note=x", "--wait"}, &out, &errBuf, hc, At{Machine: "m1", Session: "s1", Cwd: "/"}); code != 0 || !strings.Contains(out.String(), "allowed") {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
}

func TestUtilsNamesCLI(t *testing.T) {
	t.Parallel()
	var lastAdd api.NamePoolAdd
	var lastRemove api.NamePoolRemove
	var lastNode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastNode = r.URL.Query().Get("node")
		node := lastNode
		if node == "" {
			node = "Kumo-2"
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/internal/utils/names":
			_ = json.NewEncoder(w).Encode(api.NamePool{
				Node: node, Total: 2, Active: 1, Free: 1,
				Entries: []api.NamePoolEntry{
					{Name: "Lumina", Active: true, Agent: api.AgentAgy, Model: "gemini-4-neon"},
					{Name: "Sora", Builtin: true, UsedEver: true},
					{Name: "Kaze", Reserved: "Scout"},
				},
			})
		case r.Method == "POST" && r.URL.Path == "/v1/internal/utils/names":
			_ = json.NewDecoder(r.Body).Decode(&lastAdd)
			_ = json.NewEncoder(w).Encode(api.NamePoolAddResult{Node: node, Added: 2, Total: 4, Free: 3})
		case r.Method == "DELETE" && r.URL.Path == "/v1/internal/utils/names":
			_ = json.NewDecoder(r.Body).Decode(&lastRemove)
			_ = json.NewEncoder(w).Encode(api.NamePoolRemoveResult{Node: node, Removed: 1, Builtin: []string{"Sora"}, Total: 3, Free: 2})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	hc := srv.Client()
	// Route requests with dummy host "http://ir" to httptest server.
	orig := hc.Transport
	hc.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		clone := req.Clone(req.Context())
		clone.URL.Scheme = "http"
		clone.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		return orig.RoundTrip(clone)
	})
	runCLI := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		code := RunAt(args, &out, &errBuf, hc, At{Machine: "m1", Session: "s1", Cwd: "/"})
		return code, out.String(), errBuf.String()
	}

	// List with --free filter: neither active nor reserved.
	if code, out, errOut := runCLI("utils", "names", "list", "--free"); code != 0 ||
		!strings.Contains(out, "Sora") || strings.Contains(out, "Lumina") || strings.Contains(out, "Kaze") {
		t.Fatalf("list --free: code=%d out=%q err=%q", code, out, errOut)
	}
	// All of them: who has one, and whose it is kept for.
	if code, out, _ := runCLI("utils", "names", "list"); code != 0 || !strings.Contains(out, "Sora") || !strings.Contains(out, "Scout") || !strings.Contains(out, "gemini-4-neon") {
		t.Fatalf("list: code=%d out=%q", code, out)
	}
	// List with --node before action
	if code, out, errOut := runCLI("utils", "names", "--node", "StarFX-GServ", "list"); code != 0 || lastNode != "StarFX-GServ" {
		t.Fatalf("list --node before action: code=%d node=%q out=%q err=%q", code, lastNode, out, errOut)
	}
	// Add with --node; commas and spaces split names.
	if code, out, errOut := runCLI("utils", "names", "add", "--node", "StarFX-GServ", "Astra,Vega", "Rin"); code != 0 || lastNode != "StarFX-GServ" {
		t.Fatalf("add: code=%d node=%q out=%q err=%q", code, lastNode, out, errOut)
	}
	if strings.Join(lastAdd.Names, " ") != "Astra Vega Rin" {
		t.Fatalf("add payload: %+v", lastAdd)
	}
	if code, _, _ := runCLI("utils", "names", "add", "--for", "claude", "Ren"); code == 0 {
		t.Fatal("add accepted an unknown flag")
	}
	// Remove with --node: a built-in name is said not removed.
	if code, out, errOut := runCLI("utils", "names", "remove", "--node", "StarFX-GServ", "Sora", "Tomori"); code != 0 || lastNode != "StarFX-GServ" ||
		!strings.Contains(errOut, "Sora") {
		t.Fatalf("remove: code=%d node=%q out=%q err=%q", code, lastNode, out, errOut)
	}
	if strings.Join(lastRemove.Names, " ") != "Sora Tomori" {
		t.Fatalf("remove payload: %+v", lastRemove)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
