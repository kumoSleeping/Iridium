package desktop

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/computer/join"
)

func TestDesktopAgentLinkUpgrade(t *testing.T) {
	// Keep the Unix socket path short even under a long system temp directory.
	dir, err := os.MkdirTemp("", "ir-link-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	for _, env := range []string{"HOME", "XDG_STATE_HOME", "LOCALAPPDATA", "USERPROFILE"} {
		t.Setenv(env, dir)
	}
	const node = "aaaaaaaaaaaaaaaa"
	const owner = "bbbbbbbbbbbbbbbb/owner"
	var upgrades, creates, patches, updates atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" || r.URL.Path != "/v1/internal/exec/upgrade" || r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Node    string
			Offered []string
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Node != node || len(req.Offered) != 1 || req.Offered[0] != "codex" {
			t.Error("wrong upgrade request")
			return
		}
		upgrades.Add(1)
		json.NewEncoder(w).Encode(map[string]string{"owner": owner, "token": "fixture", "node": "bbbbbbbbbbbbbbbb", "app": node})
	}))
	defer peer.Close()
	base, err := join.BaseDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, "tokens", join.Key(peer.URL))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}

	sock := filepath.Join(dir, "socket")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/internal/me", func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(api.Me{Node: node}) })
	created := api.ServerLink{ID: "auto", URL: peer.URL, On: true}
	mux.HandleFunc("GET /v1/internal/serverlinks", func(w http.ResponseWriter, r *http.Request) {
		links := []api.ServerLink{{ID: "manual", URL: "https://manual.example", On: true}}
		if creates.Load() > 0 {
			links = append(links, created)
		}
		json.NewEncoder(w).Encode(links)
	})
	mux.HandleFunc("POST /v1/internal/serverlinks", func(w http.ResponseWriter, r *http.Request) {
		var link api.NewServerLink
		if json.NewDecoder(r.Body).Decode(&link) != nil || len(link.Users) != 1 || link.Users[0].Who != owner {
			t.Error("wrong link recipient")
			return
		}
		u := link.Users[0]
		if u.Admin || u.Bash || u.All || u.ShareLink || len(u.Guilds) > 0 || !slices.Equal(u.Harness, []string{"codex"}) {
			t.Error("expected only the selected Agent")
		}
		creates.Add(1)
		json.NewEncoder(w).Encode(created)
	})
	mux.HandleFunc("PATCH /v1/internal/serverlinks/auto", func(w http.ResponseWriter, r *http.Request) {
		var patch api.ServerLinkPatch
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			t.Error(err)
			return
		}
		switch patches.Add(1) {
		case 1:
			if patch.On == nil || *patch.On {
				t.Error("expected revocation")
			}
		default:
			t.Error("repeated update")
		}
	})
	mux.HandleFunc("GET /v1/internal/machines/link:auto/access", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(api.MachineAccess{Users: []api.MachineMember{{Who: owner, Harness: []string{"codex"}}}})
	})
	mux.HandleFunc("PUT /v1/internal/machines/link:auto/access/{who}", func(w http.ResponseWriter, r *http.Request) {
		var grant api.MachineGrant
		if json.NewDecoder(r.Body).Decode(&grant) != nil || r.PathValue("who") != owner || !slices.Equal(grant.Harness, []string{"claude"}) || grant.Admin || grant.Bash || grant.All {
			t.Error("bad grant update")
		}
		updates.Add(1)
	})
	local := &http.Server{Handler: mux}
	go local.Serve(ln)
	defer local.Close()
	cfg := filepath.Join(dir, "config.json")
	raw, _ := json.Marshal(map[string]string{"socket": sock, "stateDir": dir})
	if err := os.WriteFile(cfg, raw, 0600); err != nil {
		t.Fatal(err)
	}
	s := Server{URL: peer.URL, Link: true, Off: true, Computer: "fixture"}
	c := Config{AgentOn: true, PickedAgents: []string{"codex"}, Servers: []Server{s, {URL: "https://manual.example", Link: true}, {URL: "http://localhost", Local: true}}}
	if !c.wantsCode(s) {
		t.Fatal("Agent-only join did not request a code")
	}
	if out := effectiveJoinServer(dir, c, s); !out.NoShell || out.CU || !isNoFSRoots(out.Roots) {
		t.Fatal("Agent-only pairing enabled another capability")
	}
	if err := syncPeerLinks(t.Context(), cfg, c, t.Logf); err == nil || upgrades.Load() != 0 {
		t.Fatal("should wait for pairing")
	}
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	syncLinks := func() {
		t.Helper()
		if err := syncPeerLinks(t.Context(), cfg, c, t.Logf); err != nil {
			t.Fatal(err)
		}
	}
	syncLinks()
	syncLinks()
	c.PickedAgents = []string{"claude"}
	syncLinks()
	c.PickedAgents = []string{}
	if c.joinWanted(s) {
		t.Fatal("an empty selection should stop the Agent-only join")
	}
	syncLinks()
	if upgrades.Load() != 1 || creates.Load() != 1 || patches.Load() != 1 || updates.Load() != 1 {
		t.Fatalf("upgrade=%d create=%d patches=%d grants=%d", upgrades.Load(), creates.Load(), patches.Load(), updates.Load())
	}
}
