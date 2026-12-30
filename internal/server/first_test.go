package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/channel"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/store"
)

// A channel's first screen in one answer: its state, members, reads, newest log, its agents'
// states and the work under all agents' words; ?record=1 of an agent's session returns that
// session's raw transcript.
func TestFirstScreen(t *testing.T) {
	t.Parallel()
	l := start(t)
	ch := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work), Text: "first"})
	l.waitReply("web", ch, "ok: first")
	agent := l.agentOf(ch)

	type first struct {
		Session  api.SessionState                 `json:"session"`
		Page     *satori.BidiList[satori.Message] `json:"page"`
		Members  *api.ChannelMembers              `json:"members"`
		Reads    *api.ChannelReads                `json:"reads"`
		Log      *satori.BidiList[satori.Message] `json:"log"`
		Sessions map[string]api.SessionState      `json:"sessions"`
		Work     []struct {
			Session string            `json:"session"`
			Data    []json.RawMessage `json:"data"`
		} `json:"work"`
	}
	l.idle(agent)
	l.settled(agent)
	var one first
	var log1 satori.BidiList[satori.Message]
	l.want(200, "web", "GET", "/v1/internal/sessions/"+ch+"/first", nil, &one)
	l.wantSat(200, "web", "message.list", map[string]any{"channel_id": ch}, &log1)
	if one.Session.ID != ch || one.Page != nil ||
		one.Members == nil || one.Members.Channel != ch || !one.Members.Joined ||
		one.Reads == nil || one.Reads.Channel != ch ||
		one.Log == nil || len(one.Log.Data) == 0 || len(one.Log.Data) != len(log1.Data) {
		t.Fatalf("one agent channel: %+v", one)
	}
	// The channel is no session: its one agent's state comes with it, and no other.
	if len(one.Sessions) != 1 || one.Sessions[agent].ID != agent {
		t.Errorf("one agent, its sessions: %+v", one.Sessions)
	}
	// ?record=1 returns the raw transcript page (TranscriptView): the agent's session's.
	var recFirst first
	l.want(200, "web", "GET", "/v1/internal/sessions/"+agent+"/first?record=1", nil, &recFirst)
	var rec satori.BidiList[satori.Message]
	l.wantSat(200, "web", "internal/block.list", map[string]any{"channel_id": agent}, &rec)
	if recFirst.Session.ID != agent || recFirst.Page == nil || len(rec.Data) == 0 || len(recFirst.Page.Data) != len(rec.Data) || recFirst.Log != nil {
		t.Fatalf("record view: %+v", recFirst)
	}
	l.want(422, "web", "GET", "/v1/internal/sessions/none/first", nil, nil)

	// Another agent, called and answering: the log, the reads, its state, its work.
	var ms api.ChannelMembers
	l.want(200, "web", "POST", "/v1/internal/channels/"+ch+"/members", api.NewMember{Agent: api.AgentClaude}, &ms)
	second := ""
	for _, m := range ms.Members {
		if m.Session != "" && m.Session != agent {
			second = m.Session
		}
	}
	if second == "" {
		t.Fatalf("members: %+v", ms)
	}
	var two first
	l.want(200, "web", "GET", "/v1/internal/sessions/"+ch+"/first", nil, &two)
	var log satori.BidiList[satori.Message]
	l.wantSat(200, "web", "message.list", map[string]any{"channel_id": ch}, &log)
	if two.Log == nil || len(two.Log.Data) == 0 || len(two.Log.Data) != len(log.Data) || two.Reads == nil || two.Reads.Channel != ch || two.Sessions[second].ID != second || two.Sessions[agent].ID != agent || two.Page != nil {
		t.Fatalf("two agents: %+v", two)
	}

	// A channel made with a named agent: /first brings its log & agent state, and /clear replaces
	// the sole agent in place while keeping the channel and its history.
	room := l.create(200, "web", api.NewSession{
		Cwd: atHost(l.work),
		Members: &api.ChannelSetup{
			Agents: []api.NewMember{{Agent: api.AgentClaude, Nick: "solo", On: onFrom("*")}},
		},
	})
	var roomMs api.ChannelMembers
	l.want(200, "web", "GET", "/v1/internal/channels/"+room+"/members", nil, &roomMs)
	var solo string
	for _, m := range roomMs.Members {
		if m.Session != "" {
			solo = m.Session
		}
	}
	if solo == "" || solo == room {
		t.Fatalf("the channel's agent: %+v", roomMs)
	}
	if code, _ := l.send("web", room, api.Send{Text: "hello room"}); code != 200 {
		t.Fatalf("send to room: %d", code)
	}
	l.waitSaid("web", room, "@solo", "hello room")
	l.idle(solo)
	var roomFirst first
	l.want(200, "web", "GET", "/v1/internal/sessions/"+room+"/first", nil, &roomFirst)
	if roomFirst.Session.ID != room || roomFirst.Log == nil || len(roomFirst.Log.Data) < 2 || roomFirst.Sessions[solo].ID != solo {
		t.Fatalf("room first: %+v", roomFirst)
	}
	code, cr := l.send("web", room, api.Send{Text: "/clear"})
	if code != 200 || cr.Session != room {
		t.Fatalf("clear room solo: %d %+v", code, cr)
	}
	l.want(200, "web", "GET", "/v1/internal/channels/"+room+"/members", nil, &roomMs)
	var nextSolo string
	for _, m := range roomMs.Members {
		if m.Session != "" {
			nextSolo = m.Session
		}
	}
	if nextSolo == "" || nextSolo == solo || nextSolo == room {
		t.Fatalf("room agent not replaced in place: old=%s new=%s members=%+v", solo, nextSolo, roomMs)
	}
	// History stays in the channel and the replacement agent answers under the same nick.
	var roomLog satori.BidiList[satori.Message]
	l.wantSat(200, "web", "message.list", map[string]any{"channel_id": room}, &roomLog)
	if len(roomLog.Data) < 2 {
		t.Fatalf("room history lost: %d", len(roomLog.Data))
	}
	if code, _ := l.send("web", room, api.Send{Text: "after clear"}); code != 200 {
		t.Fatalf("send after clear: %d", code)
	}
	l.waitSaid("web", room, "@solo", "after clear")
}

func TestWorkAt(t *testing.T) {
	bs := []api.Block{{At: "1.0", Kind: "user"}, {At: "2.0", Kind: "thinking"}, {At: "3.0", Kind: "tool"}, {At: "4.0", Kind: "assistant", Text: "said"}, {At: "5.0", Kind: "tool"}, {At: "6.0", Kind: "assistant", Text: "last"}}
	if got := workAt(bs, "6.0", nil, 0); len(got) != 1 || got[0] != 4 {
		t.Errorf("before a block: %v", got)
	}
	if got := workAt(bs, "4.0", nil, 0); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Errorf("before a block, to the input: %v", got)
	}
	if got := workAt(bs, "", new(int64(1)), 5); len(got) != 3 || got[0] != 1 || got[2] != 3 {
		t.Errorf("lines from..to: %v", got)
	}
	// A session called first, its record empty then: its stretch begins at line 0.
	if got := workAt(bs, "", new(int64(0)), 5); len(got) != 3 || got[0] != 1 || got[2] != 3 {
		t.Errorf("lines 0..to: %v", got)
	}
	if got := workAt(bs, "", new(int64(2)), 0); got != nil {
		t.Errorf("no place: %v", got)
	}
}

// The log is processed newest first. Spans may overlap and a result can be on the
// next page: each message's work is what lies in its own bounds.
func TestFirstWorkRanges(t *testing.T) {
	log := &firstPage{Data: []json.RawMessage{
		json.RawMessage(`{"user":{"id":"home/agent:a"},"content":"<iridium:work steps=\"1\" from=\"0\" to=\"30\"/>"}`),
		json.RawMessage(`{"user":{"id":"home/agent:a"},"content":"<iridium:work steps=\"2\" from=\"10\" to=\"50\"/>"}`),
	}}
	ask := func(_, path string, body any) (json.RawMessage, int) {
		b, _ := json.Marshal(body)
		var q struct {
			Next string
			Data struct{ Brief bool } `json:"_data"`
		}
		if path != "/v1/internal/block.list" || json.Unmarshal(b, &q) != nil || !q.Data.Brief {
			return nil, 400
		}
		if q.Next == "0" {
			return json.RawMessage(`{"_data":{"brief":true,"start":0,"end":20,"blocks":[{"kind":"thinking","at":"0.0","text":"…"},{"kind":"tool","at":"10.0","id":"edit"}]}}`), 200
		}
		return json.RawMessage(`{"_data":{"brief":true,"start":20,"end":60,"blocks":[{"kind":"result","at":"20.0","id":"edit","error":true,"images":[{"mime":"image/png"}]},{"kind":"tool","at":"30.0","id":"test"},{"kind":"tool","at":"50.0","id":"later"}]}}`), 200
	}
	work := firstWorks("home", ask, log, "", 0)
	if len(work) != 2 {
		t.Fatalf("work of two messages: %+v", work)
	}
	newer, older := work[0].Blocks, work[1].Blocks
	if len(newer) != 2 || newer[0].ID != "edit" || newer[0].Result == nil || !newer[0].Result.Error || len(newer[0].Result.Images) != 1 || newer[1].ID != "test" ||
		len(older) != 2 || older[0].Text != "…" || older[1].ID != "edit" {
		t.Fatalf("newer: %+v; older: %+v", newer, older)
	}
}

func TestBriefWork(t *testing.T) {
	want := api.Image{Mime: "image/png", W: 20, H: 10, Unsent: true}
	raw := want
	raw.Data, raw.Handle, raw.Later = "private pixels", "private handle", true
	blocks := []api.Block{
		{At: "1.0", Kind: api.BlockKindThinking, Text: "   "},
		{At: "2.0", Kind: api.BlockKindThinking, Text: "private thought"},
		{At: "3.0", Kind: api.BlockKindTool, ID: "t1", Name: "Edit",
			Input:  `{"file_path":"/a/b.go","old_string":"line1\nline2","new_string":"line1\nline2b\nline3"}`,
			Result: &api.Result{At: "4.0", Time: 200, Text: "private output", Images: []api.Image{raw}}},
	}
	blocks = append(blocks, api.Block{At: "4.1", Kind: api.BlockKindSystem, Event: api.SystemEventCompact, Compact: &api.Compaction{Before: 50, After: 12}, Text: "private context"})
	p := satori.BriefPage(api.MessagePage{Blocks: blocks}, strings.TrimSpace)
	work := briefSpan(p.Blocks, "", new(int64(0)), 5, 0)
	if len(work) != 3 || work[0].Text != "private thought" || work[2].Compact == nil || work[2].Compact.After != 12 || work[2].Text != "" {
		t.Fatalf("brief thinking: %+v", work)
	}
	eb := work[1]
	if eb.Result == nil || eb.Result.Text != "" || !slices.Equal(eb.Result.Images, []api.Image{want}) || eb.Result.Time != 200 {
		t.Fatalf("brief result: %+v", eb.Result)
	}
	var in map[string]any
	if err := json.Unmarshal([]byte(eb.Input), &in); err != nil {
		t.Fatalf("brief input json: %v (%s)", err, eb.Input)
	}
	if in["file_path"] != "/a/b.go" || in["old_string"] != nil || in["new_string"] != nil {
		t.Fatalf("brief edit input kept heavy fields: %v", in)
	}
	diff, _ := in["_diff"].(map[string]any)
	if diff["added"] != float64(2) || diff["taken"] != float64(1) {
		t.Fatalf("brief edit _diff: got %v, want +2 -1", diff)
	}
}

// A message carrying both <iridium:work> and pre-reply _data.from..to collects both spans,
// including an empty completed span so the client does not re-fetch it on mount.
func TestFirstWorksDualSpan(t *testing.T) {
	log := &firstPage{Data: []json.RawMessage{
		json.RawMessage(`{"user":{"id":"home/agent:a"},"content":"<iridium:work steps=\"1\" from=\"10\" to=\"20\"/>","_data":{"from":0,"to":10}}`),
	}}
	ask := func(_, path string, body any) (json.RawMessage, int) {
		if path != "/v1/internal/block.list" {
			return nil, 400
		}
		return json.RawMessage(`{"_data":{"brief":true,"start":0,"end":25,"blocks":[{"kind":"tool","at":"12.0","id":"t1","name":"Read"}]}}`), 200
	}
	work := firstWorks("home", ask, log, "", 0)
	if len(work) != 2 {
		t.Fatalf("dual span count = %d, want 2: %+v", len(work), work)
	}
	if work[0].From == nil || *work[0].From != 10 || work[0].To != 20 || len(work[0].Blocks) != 1 {
		t.Fatalf("work tag span = %+v, want [10,20) with 1 block", work[0])
	}
	if work[1].From == nil || *work[1].From != 0 || work[1].To != 10 || work[1].Blocks == nil || len(work[1].Blocks) != 0 {
		t.Fatalf("pre-reply span = %+v, want [0,10) with empty non-nil blocks", work[1])
	}
}

// A linked-node agent in a local channel (<other>/agent:<sid>) keeps its "<node>/" prefix for
// both the internal/block.list route and the returned firstWork.Session key, matching the client.
func TestFirstWorksLinkedAgentNodePrefix(t *testing.T) {
	log := &firstPage{Data: []json.RawMessage{
		json.RawMessage(`{"user":{"id":"home/agent:a"},"content":"<iridium:work steps=\"1\" from=\"0\" to=\"5\"/>"}`),
		json.RawMessage(`{"user":{"id":"other/agent:b"},"content":"<iridium:work steps=\"1\" from=\"10\" to=\"20\"/>"}`),
	}}
	var (
		mu    sync.Mutex
		asked []string
	)
	ask := func(_, path string, body any) (json.RawMessage, int) {
		if path != "/v1/internal/block.list" {
			return nil, 400
		}
		b, _ := json.Marshal(body)
		var q struct {
			ChannelID string `json:"channel_id"`
		}
		_ = json.Unmarshal(b, &q)
		mu.Lock()
		asked = append(asked, q.ChannelID)
		mu.Unlock()
		switch q.ChannelID {
		case "a":
			return json.RawMessage(`{"_data":{"brief":true,"start":0,"end":10,"blocks":[{"kind":"tool","at":"1.0","id":"t1","name":"Read"}]}}`), 200
		case "other/b":
			return json.RawMessage(`{"_data":{"brief":true,"start":10,"end":25,"blocks":[{"kind":"tool","at":"12.0","id":"t2","name":"Bash"}]}}`), 200
		default:
			return nil, 404
		}
	}
	work := firstWorks("home", ask, log, "", 0)
	if len(work) != 2 {
		t.Fatalf("linked agent work count = %d, want 2 (asked=%v): %+v", len(work), asked, work)
	}
	if work[0].Session != "other/b" || len(work[0].Blocks) != 1 {
		t.Fatalf("linked agent work = %+v, want session other/b with 1 block", work[0])
	}
	if work[1].Session != "a" || len(work[1].Blocks) != 1 {
		t.Fatalf("local agent work = %+v, want session a with 1 block", work[1])
	}
}

// When a work span runs past firstWorks' 4-page cap with more transcript pages remaining,
// To is clamped to the last fetched End so the client resumes from there instead of sealing early.
func TestFirstWorksTruncatedTo(t *testing.T) {
	log := &firstPage{Data: []json.RawMessage{
		json.RawMessage(`{"user":{"id":"home/agent:a"},"content":"<iridium:work steps=\"5\" from=\"0\" to=\"100\"/>"}`),
	}}
	calls := 0
	ask := func(_, path string, body any) (json.RawMessage, int) {
		if path != "/v1/internal/block.list" {
			return nil, 400
		}
		calls++
		start := int64((calls - 1) * 10)
		end := start + 10
		return json.RawMessage(fmt.Sprintf(`{"_data":{"brief":true,"start":%d,"end":%d,"more":true,"blocks":[{"kind":"tool","at":"%d.0","id":"t%d","name":"Read"}]}}`, start, end, start+1, calls)), 200
	}
	work := firstWorks("home", ask, log, "", 0)
	if calls != 4 {
		t.Fatalf("block.list calls = %d, want 4", calls)
	}
	if len(work) != 1 || work[0].To != 40 {
		t.Fatalf("truncated work = %+v, want To=40", work)
	}
	// Multiple spans for the same session reuse already fetched pages instead of fetching per message.
	log2 := &firstPage{Data: []json.RawMessage{
		json.RawMessage(`{"user":{"id":"home/agent:a"},"content":"<iridium:work steps=\"1\" from=\"0\" to=\"5\"/>"}`),
		json.RawMessage(`{"user":{"id":"home/agent:a"},"content":"<iridium:work steps=\"1\" from=\"5\" to=\"8\"/>"}`),
		json.RawMessage(`{"user":{"id":"home/agent:a"},"content":"<iridium:work steps=\"1\" from=\"8\" to=\"10\"/>"}`),
	}}
	batched := 0
	askBatch := func(_, path string, body any) (json.RawMessage, int) {
		batched++
		return json.RawMessage(`{"_data":{"brief":true,"start":0,"end":12,"more":false,"blocks":[{"kind":"tool","at":"1.0","id":"t1","name":"Read"},{"kind":"tool","at":"6.0","id":"t2","name":"Read"},{"kind":"tool","at":"9.0","id":"t3","name":"Read"}]}}`), 200
	}
	if got := firstWorks("home", askBatch, log2, "", 0); len(got) != 3 || batched != 1 {
		t.Fatalf("batched spans = %d, block.list calls = %d (want 3 spans, 1 call)", len(got), batched)
	}
}

// Cross-Link GET /v1/internal/channels/{id}/work rewrites session IDs to the viewer's node
// perspective, masks registered secrets, and enforces the caller's record access rights.
func TestChannelWorkCrossLink(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	pairBoth(t, a, b)

	const secretVal = "super-secret-work-token-98765"
	a.want(200, "web", "PUT", "/v1/internal/secrets/WORK_KEY", api.SetSecret{Value: secretVal}, nil)

	ch := a.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(a.work), Text: "run " + secretVal})
	a.waitReply("web", ch, "ok:")
	sessA := a.agentOf(ch)
	a.idle(sessA)
	a.settled(sessA)

	// Join B's own session into A's channel so A stores its author as <B>/agent:<sessB>.
	chB := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work), Text: "hi from B"})
	b.waitReply("web", chB, "ok: hi from B")
	sessB := b.agentOf(chB)
	b.idle(sessB)
	b.settled(sessB)
	var ms api.ChannelMembers
	a.want(200, "web", "POST", "/v1/internal/channels/"+ch+"/members", api.NewMember{Session: b.s.self + "/" + sessB, Nick: "peerbot"}, &ms)

	// Attach work tags for both A's agent and B's agent pointing to their recorded lines.
	var endA, endB satori.BidiList[satori.Message]
	a.wantSat(200, "web", "internal/block.list", map[string]any{"channel_id": sessA}, &endA)
	b.wantSat(200, "web", "internal/block.list", map[string]any{"channel_id": sessB}, &endB)
	if _, _, err := a.s.st.AddChannelMessage(store.ChannelMessage{
		Channel: ch, Author: a.s.self + "/agent:" + sessA, Kind: channel.KindSaid,
		Text: fmt.Sprintf(`<iridium:work steps="1" from="0" to="%d"/>done A`, len(endA.Data)+1),
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.s.st.AddChannelMessage(store.ChannelMessage{
		Channel: ch, Author: b.s.self + "/agent:" + sessB, Kind: channel.KindSaid,
		Text: fmt.Sprintf(`<iridium:work steps="1" from="0" to="%d"/>done B`, len(endB.Data)+1),
	}); err != nil {
		t.Fatal(err)
	}

	type workReply struct {
		Work []firstWork `json:"work"`
	}
	var farWork workReply
	var rawBuf json.RawMessage
	path := "/v1/internal/channels/" + url.PathEscape(a.s.self+"/"+ch) + "/work"
	b.want(200, "web", "GET", path, nil, &rawBuf)
	if strings.Contains(string(rawBuf), secretVal) {
		t.Fatalf("cross-link /work leaked secret: %s", rawBuf)
	}
	if err := json.Unmarshal(rawBuf, &farWork); err != nil {
		t.Fatalf("unmarshal /work: %v (%s)", err, rawBuf)
	}
	sessions := map[string]bool{}
	for _, w := range farWork.Work {
		sessions[w.Session] = true
	}
	if !sessions[a.s.self+"/"+sessA] {
		t.Fatalf("cross-link /work session rewrite = %v, want %q", sessions, a.s.self+"/"+sessA)
	}
	// A's own caller gets both its local session and B's remote session (with B prefix).
	var localWork workReply
	a.want(200, "web", "GET", "/v1/internal/channels/"+ch+"/work", nil, &localWork)
	localSessions := map[string]bool{}
	for _, w := range localWork.Work {
		localSessions[w.Session] = true
	}
	// B's unshared session stays omitted unless block.list itself permits A to read it.
	bRaw := a.do("web", "POST", "/v1/internal/block.list", map[string]any{"channel_id": b.s.self + "/" + sessB}, nil)
	if !localSessions[sessA] {
		t.Fatalf("local /work sessions = %v, want %q", localSessions, sessA)
	}
	if localSessions[b.s.self+"/"+sessB] != (bRaw == 200) {
		t.Fatalf("local /work for B session = %v while block.list status = %d", localSessions[b.s.self+"/"+sessB], bRaw)
	}
	// Confirm rewriteWorkSessions covers peer-local, viewer-local, and third-node IDs.
	rawRewrite := rewriteWorkSessions(
		[]byte(`{"work":[{"session":"sa","blocks":[]},{"session":"nodeB/sb","blocks":[]},{"session":"nodeC/sc","blocks":[]}]}`),
		"nodeA", "nodeB",
	)
	var rw workReply
	if err := json.Unmarshal(rawRewrite, &rw); err != nil {
		t.Fatal(err)
	}
	if got := []string{rw.Work[0].Session, rw.Work[1].Session, rw.Work[2].Session}; !slices.Equal(got, []string{"nodeA/sa", "sb", "nodeC/sc"}) {
		t.Fatalf("rewriteWorkSessions = %v, want [nodeA/sa sb nodeC/sc]", got)
	}

	// A guest without record access gets no work blocks for private sessions.
	guest := a.addGuest("viewer")
	mb, _ := json.Marshal(map[string]any{"channel_id": ch})
	mreq, _ := http.NewRequest("POST", a.base+"/v1/message.list", bytes.NewReader(mb))
	mreq.Header.Set("Authorization", "Bearer "+a.s.webToken)
	mreq.Header.Set(HeaderLogin, guest)
	mreq.Header.Set(satori.HeaderPlatform, a.s.self)
	mreq.Header.Set(satori.HeaderUser, guest)
	mreq.Header.Set("Content-Type", "application/json")
	mresp, err := http.DefaultClient.Do(mreq)
	if err != nil {
		t.Fatal(err)
	}
	mresp.Body.Close()
	if code := a.asLogin(a.s.webToken, guest, "GET", "/v1/internal/channels/"+ch+"/work", nil, nil); code != mresp.StatusCode || (code != 403 && code != 404 && code != 422) {
		t.Fatalf("unauthorized guest /work status = %d, message.list = %d (want match and 403/404/422)", code, mresp.StatusCode)
	}
	// Bad query parameters are rejected with 400.
	a.want(400, "web", "GET", "/v1/internal/channels/"+ch+"/work?before=1&after=2", nil, nil)
	a.want(400, "web", "GET", "/v1/internal/channels/"+ch+"/work?limit=0", nil, nil)
}

// Old sliced spans (e.g. a tool at < to on page 1 whose image result sits on page 2 at >= to)
// still pair their result via a bounded 1-page lookahead without leaking later tools.
func TestFirstWorksPairsCrossPageResult(t *testing.T) {
	log := &firstPage{Data: []json.RawMessage{
		json.RawMessage(`{"user":{"id":"home/agent:a"},"content":"<iridium:work steps=\"1\" from=\"0\" to=\"10\"/>"}`),
	}}
	calls := 0
	ask := func(_, path string, body any) (json.RawMessage, int) {
		calls++
		m, _ := body.(map[string]any)
		switch m["next"] {
		case "0":
			return json.RawMessage(`{"next":"10","_data":{"brief":true,"start":0,"end":10,"more":false,"blocks":[{"kind":"tool","at":"8.0","id":"t1","name":"read","input":"{\"file_path\":\"/tmp/a.png\"}"}]}}`), 200
		case "10":
			return json.RawMessage(`{"_data":{"brief":true,"start":10,"end":20,"more":true,"blocks":[{"kind":"result","at":"12.0","id":"t1","images":[{"mime":"image/png","w":1325,"h":945}]},{"kind":"tool","at":"14.0","id":"t2","name":"bash","input":"{\"command\":\"ls\"}"}]}}`), 200
		default:
			t.Fatalf("unexpected block.list next=%v", m["next"])
			return nil, 400
		}
	}
	work := firstWorks("home", ask, log, "", 0)
	if calls != 2 || len(work) != 1 || len(work[0].Blocks) != 1 {
		t.Fatalf("calls=%d work=%+v", calls, work)
	}
	b := work[0].Blocks[0]
	if b.ID != "t1" || b.Result == nil || b.Result.At != "12.0" || len(b.Result.Images) != 1 || b.Result.Images[0].W != 1325 {
		t.Fatalf("paired block = %+v, want image result at 12.0", b)
	}
}
