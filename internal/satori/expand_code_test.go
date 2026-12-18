package satori

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/passthrough"
)

func TestExpandCodeBlocksFromRuntimeTrace(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)

	session := "sess-trace-1"
	t0 := time.Now().UnixMilli()

	// 1. Pure store bookkeeping call: recorded trace has 0 steps, so it produces 0 user-facing blocks.
	storeCode := `store('dev', '/@ir/host@Kumo-2/repo')`
	if err := passthrough.RecordTrace(session, passthrough.CodeTrace{
		Hash:    passthrough.CodeHash(storeCode),
		Started: t0 - 10,
		Ended:   t0 - 5,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Historical multi-step trace: read+write collapsed to edit, ir.sh with place, ir.api, and ir.cu.
	workCode := `
		const dir = load('dev') + '/';
		function change(f, fn) {
			const old = ir.read(dir + f);
			const next = fn(old);
			ir.write(dir + f, next);
		}
		change('internal/cu/engine.go', s => s.replace('old()', 'updated()\nfunc extra() {}'));
		const sh = ir.sh(load('dev'), 'git grep -n updated');
		ir.api('POST', 'message.list', { channel_id: 'c1' });
		const cu = ir.cu('host@Kumo-2', 'click E1', { input: 'system' });
		text(sh);
		image(cu.image);
	`
	mustJSON := func(v any) string {
		b, _ := json.Marshal(v)
		return string(b)
	}
	if err := passthrough.RecordTrace(session, passthrough.CodeTrace{
		Hash:    passthrough.CodeHash(workCode),
		Started: t0,
		Ended:   t0 + 50,
		Steps: []passthrough.TraceStep{
			{
				Name:   "edit",
				Input:  mustJSON(map[string]any{"file_path": "/@ir/host@Kumo-2/repo/internal/cu/engine.go", "old_string": "package cu\n\nfunc old() {}\n", "new_string": "package cu\n\nfunc updated()\nfunc extra() {}\n"}),
				Output: "ok",
			},
			{
				Name:   "bash",
				Input:  mustJSON(map[string]any{"place": "/@ir/host@Kumo-2/repo", "command": "git grep -n updated"}),
				Output: "line1\nline2\n",
			},
			{
				Name:   "bash",
				Input:  mustJSON(map[string]any{"command": `ir api message.list channel_id=c1`}),
				Output: `{"ok":true}`,
			},
			{
				Name:     passthrough.ToolICU,
				Input:    mustJSON(map[string]any{"computer": "host@Kumo-2", "script": "click E1", "input": "system"}),
				Output:   "status=accepted",
				HasImage: true,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	storeIn, _ := json.Marshal(map[string]any{"code": storeCode})
	workIn, _ := json.Marshal(map[string]any{"code": workCode})

	page := ExpandCodeBlocks(session, api.MessagePage{
		Blocks: []api.Block{
			{
				At: "10.0", Kind: api.BlockKindTool, ID: "c1", Name: "mcp__ir__ir_code",
				Input: string(storeIn), Time: t0 - 10,
				Result: &api.Result{At: "11.0", Time: t0 - 5, Text: ""},
			},
			{
				At: "20.0", Kind: api.BlockKindTool, ID: "c2", Name: "mcp__ir__ir_code",
				Input: string(workIn), Time: t0,
				Result: &api.Result{
					At:     "21.0",
					Time:   t0 + 50,
					Text:   `{"code":0,"stdout":"line1\nline2\n","stderr":""}`,
					Images: []api.Image{{Mime: "image/png", W: 8, H: 8}},
				},
			},
		},
	})

	// Pure store block omitted; work block expanded into 4 native blocks: edit, bash (sh), bash (api), icu.
	if len(page.Blocks) != 4 {
		t.Fatalf("got %d blocks, want 4: %+v", len(page.Blocks), page.Blocks)
	}

	// Block 0: collapsed edit with real path and real diff strings.
	b0 := page.Blocks[0]
	if b0.At != "20.0.0" || lineOf(b0.At) != 20 || b0.Name != "edit" {
		t.Fatalf("unexpected edit block: %+v", b0)
	}
	var editIn map[string]string
	if err := json.Unmarshal([]byte(b0.Input), &editIn); err != nil {
		t.Fatal(err)
	}
	if editIn["file_path"] != "/@ir/host@Kumo-2/repo/internal/cu/engine.go" {
		t.Fatalf("expected resolved file_path, got %q", editIn["file_path"])
	}
	if !strings.Contains(editIn["old_string"], "func old()") || !strings.Contains(editIn["new_string"], "func extra()") {
		t.Fatalf("expected real old/new diff strings, got %+v", editIn)
	}

	// Block 1: ir.sh projected as bash with place and real unescaped stdout.
	b1 := page.Blocks[1]
	if b1.At != "20.0.1" || b1.Name != "bash" {
		t.Fatalf("unexpected sh block: %+v", b1)
	}
	var shIn map[string]string
	if err := json.Unmarshal([]byte(b1.Input), &shIn); err != nil {
		t.Fatal(err)
	}
	if shIn["place"] != "/@ir/host@Kumo-2/repo" || shIn["command"] != "git grep -n updated" {
		t.Fatalf("unexpected sh input: %+v", shIn)
	}
	if b1.Result == nil || b1.Result.Text != "line1\nline2\n" || b1.Result.Error {
		t.Fatalf("unexpected sh result: %+v", b1.Result)
	}

	// Block 2: ir.api projected as native bash `ir api ...`.
	b2 := page.Blocks[2]
	if b2.Name != "bash" || !strings.Contains(b2.Input, "ir api message.list") {
		t.Fatalf("unexpected api block: %+v", b2)
	}

	// Block 3: ir.cu kept as native icu, with transcript images attached to orig's Result.At ("21.0").
	b3 := page.Blocks[3]
	if b3.Name != passthrough.ToolICU {
		t.Fatalf("expected icu block, got %q", b3.Name)
	}
	if b3.Result == nil || b3.Result.At != "21.0" || len(b3.Result.Images) != 1 {
		t.Fatalf("expected transcript images attached to orig result.At, got %+v", b3.Result)
	}

	// BlockAt lookup works on synthetic child IDs.
	found, ok := page.BlockAt("20.0.1")
	if !ok || found.Name != "bash" {
		t.Fatalf("BlockAt(20.0.1) failed: ok=%v block=%+v", ok, found)
	}

	// BriefPage preserves place on expanded bash blocks and the script and input mode on icu.
	brief := BriefPage(page, func(s string) string { return s })
	var briefSh map[string]any
	if err := json.Unmarshal([]byte(brief.Blocks[1].Input), &briefSh); err != nil {
		t.Fatal(err)
	}
	if briefSh["place"] != "/@ir/host@Kumo-2/repo" || briefSh["command"] != "git grep -n updated" {
		t.Fatalf("BriefPage dropped place/command: %+v", briefSh)
	}
	var briefICU map[string]any
	if err := json.Unmarshal([]byte(brief.Blocks[3].Input), &briefICU); err != nil {
		t.Fatal(err)
	}
	if briefICU["computer"] != "host@Kumo-2" || briefICU["script"] != "click E1" || briefICU["input"] != nil {
		t.Fatalf("BriefPage dropped icu fields: %+v", briefICU)
	}
}

func TestExpandCodeBlocksStaticFallbackHarumiPattern(t *testing.T) {
	// Historical untraced ir_code call matching Harumi's real-world script:
	// dynamic load('dev'), change(f, fn) read+write helper, and JSON-stringified ir.sh output.
	code := `
		const dir = load('dev') + '/';
		function change(f, fn) {
			const old = ir.read(dir + f);
			const next = fn(old);
			ir.write(dir + f, next);
		}
		change('internal/cu/engine.go', s => s.replace('a', 'b'));
		change('internal/cu/window_darwin.go', s => s.replace('c', 'd'));
		text(ir.sh(load('dev'), 'git grep -n WindowBackend -- internal/cu/'));
	`
	rawIn, _ := json.Marshal(map[string]any{"code": code})
	rawOut, _ := json.Marshal(map[string]any{
		"code":   0,
		"stdout": "171: wb, ok := e.backend.(WindowBackend)\n194: return resolveWindowQuery(wins, query)\n",
		"stderr": "",
	})

	page := ExpandCodeBlocks("", api.MessagePage{
		Blocks: []api.Block{
			{
				At: "30.0", Kind: api.BlockKindTool, ID: "call_h1", Name: "ir_code",
				Input: string(rawIn),
			},
			// Detached result block (as Codex/pi transcripts emit).
			{
				At: "31.0", Kind: api.BlockKindResult, ID: "call_h1",
				Text: string(rawOut),
			},
		},
	})

	// Expect 2 collapsed edits (no duplicate read+write) + 1 bash; detached result consumed.
	if len(page.Blocks) != 3 {
		t.Fatalf("got %d blocks, want 3: %+v", len(page.Blocks), page.Blocks)
	}
	for i, wantPath := range []string{"internal/cu/engine.go", "internal/cu/window_darwin.go"} {
		b := page.Blocks[i]
		if b.Name != "edit" {
			t.Fatalf("block %d: got name %q, want edit", i, b.Name)
		}
		var in map[string]string
		if err := json.Unmarshal([]byte(b.Input), &in); err != nil {
			t.Fatal(err)
		}
		if in["file_path"] != wantPath {
			t.Fatalf("block %d: got path %q, want %q (must not have '*' prefix)", i, in["file_path"], wantPath)
		}
	}
	sh := page.Blocks[2]
	if sh.Name != "bash" {
		t.Fatalf("block 2: got %q, want bash", sh.Name)
	}
	if sh.Result == nil || !strings.Contains(sh.Result.Text, "171: wb, ok") || !strings.Contains(sh.Result.Text, "\n194:") {
		t.Fatalf("expected unwrapped real newlines in bash output, got %+v", sh.Result)
	}
	if strings.HasPrefix(strings.TrimSpace(sh.Result.Text), "{") {
		t.Fatalf("output should not remain raw shell JSON: %q", sh.Result.Text)
	}
}

func TestExpandCodeBlocksStaticHidesPureBookkeeping(t *testing.T) {
	rawIn, _ := json.Marshal(map[string]any{"code": `const d = load('dev'); store('k', d + '/sub')`})
	page := ExpandCodeBlocks("", api.MessagePage{
		Blocks: []api.Block{
			{
				At: "40.0", Kind: api.BlockKindTool, ID: "c_noop", Name: "ir_code",
				Input:  string(rawIn),
				Result: &api.Result{At: "41.0", Text: ""},
			},
		},
	})
	if len(page.Blocks) != 0 {
		t.Fatalf("expected pure store/load call to be hidden, got %+v", page.Blocks)
	}
}

func TestBlockGetSyntheticChildFallbackForOlderPeer(t *testing.T) {
	r := newRig(t)
	r.f.addSession("s-code", 0)
	code := `ir.edit('/repo/a.go', 'old', 'new'); ir.bash('go test ./...')`
	rawIn, _ := json.Marshal(map[string]any{"code": code})
	// Simulate an older Link peer that returns raw unexpanded ir_code blocks from Messages.
	r.f.addBlock("s-code", api.Block{
		Kind:   api.BlockKindTool,
		ID:     "raw1",
		Name:   "ir_code",
		Input:  string(rawIn),
		Result: &api.Result{At: "0.1", Text: "PASS\n"},
	})

	var m Message
	codeStatus, e := r.as("u1", "internal/block.get", map[string]string{
		"channel_id": "s-code",
		"message_id": "0.0.1",
	}, &m)
	if codeStatus != 200 {
		t.Fatalf("block.get synthetic child failed: status=%d err=%+v", codeStatus, e)
	}
	if !strings.Contains(m.Content, "go test ./...") || !strings.Contains(m.Content, "PASS") {
		t.Fatalf("expected expanded bash block from synthetic child id, got %+v", m)
	}
}
