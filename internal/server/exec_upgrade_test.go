package server

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cu "github.com/kumoSleeping/iridium/icu"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/cuhost"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/remote"
	"github.com/kumoSleeping/iridium/internal/remote/executor"
	"github.com/kumoSleeping/iridium/internal/remote/wire"
	"github.com/kumoSleeping/iridium/internal/session"
)

// Verifies that a lightweight computer connection with Shell=false and CU=true (zero SQLite
// server on the client) executes ICU scripts and live preview streams via CapCU, and can
// seamlessly upgrade in-place (`POST /v1/internal/exec/upgrade`) into an outbound Link node.
func TestLightweightCapCUAndSeamlessExecUpgrade(t *testing.T) {
	t.Parallel()
	hub := &remote.Hub{}
	s, cfg, work := setupWith(t, func(o *session.Options) { o.Remote = hub })
	provider := serveLive(t, s, cfg, work, func(s *Server, _ config.Config, _ string) {
		s.Remote = hub
		s.WatchMachines()
	})

	tok := provider.newApp("winsov")
	provider.mine(tok.App.ID)

	img := image.NewRGBA(image.Rect(0, 0, 640, 400))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{235, 240, 250, 255}}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(40, 40, 180, 100), image.Black, image.Point{}, draw.Src)
	cuh := cuhost.NewWith(func() (cu.Backend, error) { return cuScreen{img: img}, nil }, nil)

	exe, err := executor.New(executor.Options{
		URL:    "ws" + strings.TrimPrefix(provider.base, "http") + "/v1/internal/exec",
		Token:  tok.Token,
		State:  filepath.Join(t.TempDir(), "state"),
		Roots:  []string{t.TempDir()},
		Shell:  false,
		CU:     true,
		CUHost: cuh,
		Logf:   t.Logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = exe.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done; exe.Close() })

	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if m := hub.Machine(tok.App.ID); m != nil && m.Has(wire.CapCU) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("executor with CapCU did not connect")
		}
	}

	// 1. CapCU computer appears in GET /v1/internal/cu/hosts and executes `shot` with Shell=false.
	targetRef := place.At("winsov", provider.s.ownName())
	var hosts []api.CUHostInfo
	provider.want(200, "web", "GET", "/v1/internal/cu/hosts", nil, &hosts)
	foundHost := false
	for _, h := range hosts {
		if h.Host == targetRef && h.Supported {
			foundHost = true
			break
		}
	}
	if !foundHost {
		t.Fatalf("expected CapCU computer %q in cu/hosts, got %+v", targetRef, hosts)
	}

	var cuRes api.CUResult
	provider.want(200, "web", "POST", "/v1/internal/cu/run", api.CURun{
		Computer: targetRef,
		Script:   "shot",
		Format:   "jpg",
	}, &cuRes)
	if !cuRes.OK || cuRes.MarkedBase64 == "" || len(cuRes.Marks) == 0 {
		t.Fatalf("expected successful CapCU shot, got %+v", cuRes)
	}

	// 2. Seamless in-place upgrade: client starts headless server and exchanges its existing
	// computer Bearer token for a pre-approved bidirectional Link token owned by the same user.
	headlessPeer := start(t)
	// A computer cannot replace an existing app with a Link.
	collision, _ := json.Marshal(ExecUpgradeRequest{Node: tok.App.ID, Offered: []string{"claude"}})
	attempt, err := http.NewRequestWithContext(ctx, http.MethodPost, provider.base+"/v1/internal/exec/upgrade", bytes.NewReader(collision))
	if err != nil {
		t.Fatal(err)
	}
	attempt.Header.Set("Content-Type", "application/json")
	attempt.Header.Set("Authorization", "Bearer "+tok.Token)
	denied, err := http.DefaultClient.Do(attempt)
	if err != nil {
		t.Fatal(err)
	}
	denied.Body.Close()
	if denied.StatusCode != http.StatusForbidden {
		t.Fatalf("upgrade collision: got %d", denied.StatusCode)
	}

	upBody, _ := json.Marshal(ExecUpgradeRequest{
		Node:    headlessPeer.s.self,
		Name:    "winsov",
		Offered: []string{"claude"},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, provider.base+"/v1/internal/exec/upgrade", bytes.NewReader(upBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("exec/upgrade status = %d, want 200", resp.StatusCode)
	}
	var upReply ExecUpgradeReply
	if err := json.NewDecoder(resp.Body).Decode(&upReply); err != nil {
		t.Fatal(err)
	}
	if upReply.Token == "" || upReply.App != headlessPeer.s.self || upReply.Owner != provider.s.personID(provider.s.meID()) {
		t.Fatal("unexpected upgrade reply")
	}

	// Connect headlessPeer outbound using the issued Link token — zero manual pairing or join codes!
	headlessPeer.want(200, "socket", "POST", "/v1/internal/serverlinks", serverlink.NewLink{
		URL:   provider.base,
		Token: upReply.Token,
		Users: []api.MachineMember{{Who: upReply.Owner, Harness: []string{"claude"}}},
	}, nil)

	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		if provider.s.nodeOnline(headlessPeer.s.self) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("upgraded Link node did not come online")
		}
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var apps api.Apps
		provider.want(200, "web", "GET", "/v1/internal/apps", nil, &apps)
		var approved, available bool
		for _, login := range apps.Logins {
			if login.App == headlessPeer.s.self && login.ID == "claude" && login.ApprovedAt > 0 {
				approved = true
			}
		}
		for _, a := range apps.Apps {
			if a.ID != headlessPeer.s.self || a.LinkGrant == nil {
				continue
			}
			available = a.Far && len(a.Shares) == 1 && a.Shares[0] == "claude" && a.Computer == nil && a.Type == "iridium"
			if approved && available {
				if g := a.LinkGrant; g.Admin || g.Bash || g.All || len(g.Guilds) != 0 || !g.Uses("claude") || g.Uses("codex") {
					t.Fatal("Agent-only Link granted unexpected access")
				}
				provider.want(200, "web", "GET", "/v1/internal/agents/claude/choices?node="+a.ID, nil, &api.AgentChoices{})
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("approved=%v available=%v", approved, available)
		}
	}
}
