package assemble

import (
	"fmt"
	"strings"
	"testing"
)

// At most MaxMsgs messages and MaxChars of words, the latest kept; the one that calls the agent
// is not counted and not cut below CallMax.
func TestFit(t *testing.T) {
	t.Parallel()
	var msgs []Msg
	for i := 1; i <= 30; i++ {
		msgs = append(msgs, Msg{Seq: int64(i), Author: "kumo", Body: fmt.Sprintf("message %d", i)})
	}
	out, more := Fit(msgs, false)
	if len(out) != MaxMsgs || more != 10 || out[0].Seq != 11 || out[len(out)-1].Seq != 30 {
		t.Fatalf("20 of 30: %d more %d, from %d", len(out), more, out[0].Seq)
	}
	// Calling: the last is the one that calls; 19 others.
	out, more = Fit(msgs, true)
	if len(out) != MaxMsgs || more != 10 || out[len(out)-1].Seq != 30 {
		t.Fatalf("calling: %d more %d", len(out), more)
	}
	// MaxChars: long ones leave out the earlier.
	long := []Msg{{Seq: 1, Body: strings.Repeat("a", 3000)}, {Seq: 2, Body: strings.Repeat("b", 3000)}, {Seq: 3, Body: strings.Repeat("c", 30000)}}
	out, more = Fit(long, true)
	if len(out) != 2 || more != 1 || out[0].Seq != 2 || out[1].Left != 10000 || Chars(out[1].Body) != CallMax {
		t.Fatalf("chars: %+v more %d", len(out), more)
	}
	// One alone past MaxChars, not the calling one: given cut.
	out, more = Fit(long[:1], false)
	if len(out) != 1 || more != 0 {
		t.Fatalf("alone: %d %d", len(out), more)
	}
	out, _ = Fit([]Msg{{Seq: 1, Body: strings.Repeat("x", 5000)}}, false)
	if out[0].Left != 1000 {
		t.Fatalf("cut: %d left", out[0].Left)
	}
	// Not inside an escape.
	if s, _ := cutBody("ab&amp;cd", 4); s != "ab" {
		t.Fatalf("cut in an escape: %q", s)
	}
}

// The words read back: the channel, its messages, the calling one's words as @name.
func TestMessagesBack(t *testing.T) {
	t.Parallel()
	in := Of(IridiumPart(Iridium{Events: []string{"e"}}), ChannelPart(Channel{ID: "c&1", Name: "x", Members: []Member{{Name: "kumo", ID: "kumo"}},
		Msgs: []Msg{{Seq: 4, Author: "Ha\"ku", Body: "a &lt; b"}, {Seq: 5, Author: "kumo", Quote: 4, Body: `<at name="Mio"/> go &amp; see`}}}))
	text := in.String()
	if ChannelOf(text) != "c&1" {
		t.Fatalf("channel: %q", ChannelOf(text))
	}
	ms := Messages(text)
	if len(ms) != 2 || ms[0].Seq != 4 || ms[0].Who != `Ha"ku` || ms[1].ID != "5" || ms[1].Who != "kumo" {
		t.Fatalf("%+v", ms)
	}
	if w, ok := Calling(text); !ok || w != "@Mio go & see" {
		t.Fatalf("calling: %q %v", w, ok)
	}
	if _, ok := Calling("[kumo] hi"); ok {
		t.Fatal("words of no channel")
	}
	if !Framed(text) || Framed("[kumo] <channel id=\"x\">") {
		t.Fatal("framed")
	}
}

// The Link hosts and Lite Bash connections of the person a turn is for: each one's system,
// files-only / not connected status; first in <iridium>, the events after it. None: omitted.
func TestComputers(t *testing.T) {
	t.Parallel()
	line := ComputersLine("kumo", []Computer{
		{Name: "host@otae", OS: "linux", Link: true},
		{Name: "host@mac", OS: "darwin", Link: true},
		{Name: "kumodeMacBoo", OS: "darwin"},
		{Name: "kumo-win", OS: "windows", Offline: true},
		{Name: "box"},
	})
	got := Of(IridiumPart(Iridium{Computers: line, Events: []string{Resumed("ir 问题")}})).String()
	want := "<iridium>\nkumo's links: host@otae (Linux), host@mac (macOS)\nkumo's Lite Bash: kumodeMacBoo (macOS), kumo-win (Windows, not connected), box\nIridium restarted"
	if !strings.HasPrefix(got, want) {
		t.Errorf("got:\n%s\nwant prefix:\n%s", got, want)
	}
	if got := ComputersLine("kumo", []Computer{{Name: "host@otae", OS: "linux", Link: true, Offline: true}}); got != "kumo's links: host@otae (Linux, not connected)" {
		t.Errorf("links only: %q", got)
	}
	if got := ComputersLine("a<b", nil); got != "" {
		t.Errorf("none should be omitted: %q", got)
	}
}

func TestUpdateAndTakePrompt(t *testing.T) {
	t.Parallel()
	upd := UpdateBlock(Update{Reason: "compacted", Agent: "agy", IR: true, Channel: "dev", ChannelID: "c1"})
	if !strings.Contains(upd, `<update reason="compacted">`) || !strings.Contains(upd, "<guild folder> is usually where work starts") || !strings.Contains(upd, "native paths are this machine only") || !strings.Contains(upd, "/@ir/ files: use ir MCP read/edit/write") || !strings.Contains(upd, "<iridium:done/>") {
		t.Fatalf("unexpected update block:\n%s", upd)
	}
	// Alone inside <iridium> before <channel>: empty <iridium> wrapper is stripped cleanly.
	in := Of(IridiumPart(Iridium{Update: upd}), ChannelPart(Channel{ID: "c1", Msgs: []Msg{{Seq: 1, Author: "kumo", Body: "hi"}}}))
	prompt, rest := TakePrompt(in)
	if prompt != upd {
		t.Fatalf("prompt:\n%s\nwant:\n%s", prompt, upd)
	}
	if strings.Contains(rest.String(), "<iridium>") || !strings.HasPrefix(rest.String(), `<channel id="c1">`) {
		t.Fatalf("rest should strip empty <iridium>:\n%s", rest.String())
	}
	// Alone with nothing after <iridium>: kept in the turn so the turn is never empty.
	alone := Of(IridiumPart(Iridium{Update: upd}))
	if p, r := TakePrompt(alone); p != "" || r.String() != alone.String() {
		t.Fatalf("alone should stay in turn: p=%q r=%q", p, r.String())
	}
}

func TestAuthorPlatformRenderAndParse(t *testing.T) {
	t.Parallel()
	in := Of(ChannelPart(Channel{
		ID: "c1",
		Msgs: []Msg{
			{Seq: 1, Author: "kumo", Body: "local"},
			{Seq: 2, Author: "kumo", Platform: "Kumo-2", Body: "from link"},
			{Seq: 3, Author: `a"b`, Platform: `QQ & "Bot"`, Quote: 2, Body: "from bot"},
		},
	}))
	text := in.String()
	if !strings.Contains(text, `<message id="1"><author name="kumo"/>local</message>`) {
		t.Fatalf("local author unexpectedly got platform:\n%s", text)
	}
	if !strings.Contains(text, `<message id="2"><author name="kumo" platform="Kumo-2"/>from link</message>`) {
		t.Fatalf("link author missing platform:\n%s", text)
	}
	ms := Messages(text)
	if len(ms) != 3 {
		t.Fatalf("parsed %d messages: %+v", len(ms), ms)
	}
	if ms[0].Who != "kumo" || ms[0].Platform != "" || ms[0].Words != "local" {
		t.Errorf("ms[0]: %+v", ms[0])
	}
	if ms[1].Who != "kumo" || ms[1].Platform != "Kumo-2" || ms[1].Words != "from link" {
		t.Errorf("ms[1]: %+v", ms[1])
	}
	if ms[2].Who != `a"b` || ms[2].Platform != `QQ & "Bot"` || ms[2].Words != `<quote id="2"/>from bot` {
		t.Errorf("ms[2]: %+v", ms[2])
	}
}

func TestSystemPromptRemoteFilePassthrough(t *testing.T) {
	t.Parallel()
	claude := System(Self{Session: "s1", Name: "agent", Agent: "claude", IR: true}).String()
	if !strings.Contains(claude, "/@ir/host@<node>/<path>") || !strings.Contains(claude, "/@ir/<name>@<node>/<path>") || !strings.Contains(claude, "single-file Read/Edit/Write") || !strings.Contains(claude, "Images: Read") {
		t.Errorf("claude prompt:\n%s", claude)
	}
	if strings.Contains(strings.ToLower(claude), "mcp") {
		t.Errorf("claude prompt unexpectedly contains mcp:\n%s", claude)
	}
	dsh := System(Self{Session: "s1", Name: "agent", Agent: "dsh", IR: true}).String()
	if !strings.Contains(dsh, "single-file read/edit/write/read_image") || !strings.Contains(dsh, "Images: read_image") {
		t.Errorf("dsh prompt:\n%s", dsh)
	}
	agy := System(Self{Session: "s1", Name: "agent", Agent: "agy", IR: true}).String()
	if !strings.Contains(agy, "read_file/edit_file/write_file are local-disk only") || !strings.Contains(agy, "/@ir/ files: use ir MCP read/edit/write") || !strings.Contains(agy, "local images: read_file") {
		t.Errorf("agy prompt:\n%s", agy)
	}
	codex := System(Self{Session: "s1", Name: "agent", Agent: "codex", IR: true}).String()
	if !strings.Contains(codex, "apply_patch/view_image are local-disk only") || !strings.Contains(codex, "/@ir/ files: use ir MCP read/edit/write") || !strings.Contains(codex, "local images: view_image") {
		t.Errorf("codex prompt:\n%s", codex)
	}
	for _, s := range []string{claude, dsh, agy, codex} {
		for _, want := range []string{
			"<channel name>: title. <guild folder>: usually where work starts.",
			"Local search, listings and commands are this machine only (native paths).",
		} {
			if !strings.Contains(s, want) {
				t.Errorf("prompt missing %q:\n%s", want, s)
			}
		}
		for _, bad := range []string{"ir_read", "see tool", "<computer>@<node>:<path>", "your files are there"} {
			if strings.Contains(strings.ToLower(s), bad) {
				t.Errorf("prompt unexpectedly contains %q:\n%s", bad, s)
			}
		}
	}
	noIR := System(Self{Session: "s1", Name: "agent", IR: false}).String()
	if strings.Contains(noIR, "/@ir/") {
		t.Errorf("system prompt without IR unexpectedly includes /@ir/")
	}
}
