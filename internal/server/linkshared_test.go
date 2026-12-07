package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/session"
)

// A shares folder groups with B over its link (docs/link.md "共享"): none at first; one shared,
// B lists the channels in it and reads them; a group not shared is not there for B, its
// channels neither listed nor read, as if there were none; taken back, none again.
func TestLinkSharedGroups(t *testing.T) {
	t.Parallel()
	b, a := start(t), startPlaced(t)
	rm := pairLink(t, a, b)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// At A: two channels, each in a workspace of its own (by its folder), words said in each.
	var ids []int64
	for _, d := range []string{"ga", "gb"} {
		if err := os.MkdirAll(filepath.Join(a.work, d), 0o755); err != nil {
			t.Fatal(err)
		}
		w, err := a.s.Discover.CreateWorkspace(filepath.Join(a.work, d), d, false)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, w.ID)
	}
	ga, gb := ids[0], ids[1]
	inA := a.create(200, "socket", api.NewSession{Cwd: filepath.Join(a.work, "ga")})
	inB := a.create(200, "socket", api.NewSession{Cwd: filepath.Join(a.work, "gb")})
	a.wantSat(200, "socket", "message.create", map[string]any{"channel_id": inA, "content": "words in ga"}, nil)
	a.wantSat(200, "socket", "message.create", map[string]any{"channel_id": inB, "content": "words in gb"}, nil)
	links := a.s.links.List()
	if len(links) != 1 || len(links[0].Groups) != 0 {
		t.Fatalf("A's links: %+v", links)
	}
	link := links[0].ID

	shared := func() []api.Shared {
		t.Helper()
		var out []api.Shared
		b.want(200, "socket", "GET", "/v1/internal/shared", nil, &out)
		return out
	}
	// Nothing shared by default: nothing listed, nothing read.
	if got := shared(); len(got) != 0 {
		t.Fatalf("shared by default: %+v", got)
	}
	if _, err := rm.ReadShared(ctx, inA, 0); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("read with nothing shared: %v", err)
	}
	b.want(422, "socket", "GET", "/v1/internal/shared/"+rm.App+"/"+inA, nil, nil)

	// A group not there is refused; one there is kept.
	a.want(400, "socket", "PATCH", "/v1/internal/serverlinks/"+link, api.ServerLinkPatch{Groups: &[]int64{gb + 100}}, nil)
	a.want(422, "socket", "PATCH", "/v1/internal/serverlinks/nolink", api.ServerLinkPatch{Groups: &[]int64{ga}}, nil)
	var v api.ServerLink
	a.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+link, api.ServerLinkPatch{Groups: &[]int64{ga, ga}}, &v)
	if !slices.Equal(v.Groups, []int64{ga}) {
		t.Fatalf("kept: %+v", v.Groups)
	}

	// B: ga and its channel; gb and its channel, nowhere.
	got := shared()
	if len(got) != 1 || got[0].App != rm.App || !got[0].Online || len(got[0].Groups) != 1 || got[0].Groups[0].ID != ga || got[0].Groups[0].Name != "ga" {
		t.Fatalf("shared: %+v", got)
	}
	if len(got[0].Sessions) != 1 || got[0].Sessions[0].ID != inA || got[0].Sessions[0].Cwd != "" {
		t.Fatalf("shared channels: %+v", got[0].Sessions)
	}
	var pg api.SharedPage
	b.want(200, "socket", "GET", "/v1/internal/shared/"+rm.App+"/"+inA, nil, &pg)
	if !slices.ContainsFunc(pg.Messages, func(m api.SharedMessage) bool { return m.Text == "words in ga" }) {
		t.Fatalf("read: %+v", pg)
	}
	for _, m := range pg.Messages {
		if strings.Contains(m.Text, "gb") {
			t.Fatalf("another group's words: %+v", m)
		}
	}
	// Outside the groups shared: refused as one not there, by the route and by the call.
	b.want(422, "socket", "GET", "/v1/internal/shared/"+rm.App+"/"+inB, nil, nil)
	if _, err := rm.ReadShared(ctx, inB, 0); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("read outside: %v", err)
	}
	if _, err := rm.ReadShared(ctx, "nothing-there", 0); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("read of none: %v", err)
	}
	// An archived one is shared no more.
	inC := a.create(200, "socket", api.NewSession{Cwd: filepath.Join(a.work, "ga")})
	if got := shared(); len(got) != 1 || len(got[0].Sessions) != 2 {
		t.Fatalf("a second in ga: %+v", got)
	}
	archived := true
	a.wantSat(200, "socket", "channel.update", patchBody(inC, api.SessionPatch{Archived: &archived}), nil)
	if got := shared(); len(got) != 1 || len(got[0].Sessions) != 1 {
		t.Fatalf("archived listed: %+v", got)
	}
	// An agent of B (its turn the host's) reads what B's people do, by the node's ID or name
	// (kumo, 2026-12-07); never a channel not shared; it writes nothing there.
	agentB := "agent-in:" + b.create(200, "socket", api.NewSession{Cwd: b.work})
	var byAgent []api.Shared
	b.want(200, agentB, "GET", "/v1/internal/shared", nil, &byAgent)
	if len(byAgent) != 1 || byAgent[0].App != rm.App || len(byAgent[0].Sessions) != 1 || byAgent[0].Sessions[0].ID != inA {
		t.Fatalf("shared, to an agent: %+v", byAgent)
	}
	node, ok := b.s.gate().Endpoint(rm.App)
	if !ok || node.Name == "" {
		t.Fatalf("A as a node at B: %+v", node)
	}
	for _, ref := range []string{rm.App + "/" + inA, node.Name + "/" + inA[:8]} {
		pg = api.SharedPage{}
		b.want(200, agentB, "GET", "/v1/internal/shared/"+ref, nil, &pg)
		if !slices.ContainsFunc(pg.Messages, func(m api.SharedMessage) bool { return m.Text == "words in ga" }) {
			t.Fatalf("read by %s, to an agent: %+v", ref, pg)
		}
	}
	b.want(422, agentB, "GET", "/v1/internal/shared/"+node.Name+"/"+inB, nil, nil)
	if code := b.do(agentB, "POST", "/v1/internal/shared/"+rm.App+"/"+inA, map[string]any{"text": "x"}, nil); code != 405 {
		t.Fatalf("written to by an agent: %d", code)
	}
	if code := b.sat(agentB, "message.create", map[string]any{"channel_id": inA, "content": "x"}, nil); code == 200 {
		t.Fatal("A's channel spoken in at B")
	}
	// No such Iridium; this one is none.
	b.want(422, "socket", "GET", "/v1/internal/shared/nobody/"+inA, nil, nil)
	b.want(422, agentB, "GET", "/v1/internal/shared/host/"+inA, nil, nil)

	// Taken back: none again.
	a.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+link, api.ServerLinkPatch{Groups: &[]int64{}}, &v)
	if got := shared(); len(got) != 0 || len(v.Groups) != 0 {
		t.Fatalf("taken back: %+v %+v", got, v.Groups)
	}
	b.want(422, "socket", "GET", "/v1/internal/shared/"+rm.App+"/"+inA, nil, nil)
}
