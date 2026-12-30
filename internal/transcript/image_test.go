package transcript

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
)

// pngOf is a w×h picture filled with c, as PNG.
func pngOf(t *testing.T, w, h int, c color.Color) []byte {
	t.Helper()
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			m.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func raw(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func TestPicturesShapes(t *testing.T) {
	pic := pngOf(t, 3, 2, color.White)
	b64 := base64.StdEncoding.EncodeToString(pic)
	content := raw([]any{
		map[string]any{"type": "text", "text": "Read image file [image/png]"},
		map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": b64}},
		map[string]any{"type": "image", "data": b64, "mimeType": "image/png"},
		map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + b64, "detail": "high"},
		map[string]any{"type": "image", "attachment": map[string]any{"attachmentId": "sha256:" + string(bytes.Repeat([]byte("a"), 64)), "mediaType": "image/webp", "width": 640, "height": 420}},
		map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": "https://example.com/a.png"}},
		map[string]any{"type": "input_image", "image_url": "https://example.com/a.png"},
	})
	got := pictures(content, false)
	if len(got) != 4 {
		t.Fatalf("pictures: %+v", got)
	}
	for i, img := range got[:3] {
		if img.Mime != "image/png" || img.W != 3 || img.H != 2 || img.Data != "" || img.Handle != "" {
			t.Errorf("picture %d on a page: %+v", i, img)
		}
	}
	if a := got[3]; a.Mime != "image/webp" || a.W != 640 || a.H != 420 || a.Handle == "" {
		t.Errorf("attachment: %+v", a)
	}
	for i, img := range pictures(content, true)[:3] {
		if img.Data != b64 {
			t.Errorf("picture %d read whole has no bytes", i)
		}
	}
	if pictures(raw("only text"), true) != nil || pictures(nil, true) != nil {
		t.Error("a string content gave pictures")
	}
	// No type in the record: its header tells.
	if got := pictures(raw([]any{map[string]any{"type": "image", "data": b64}}), false); len(got) != 1 || got[0].Mime != "image/png" {
		t.Errorf("untyped: %+v", got)
	}
}

func TestClaudeResultImage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	pic := pngOf(t, 4, 3, color.Black)
	b64 := base64.StdEncoding.EncodeToString(pic)
	lines{
		user("u1", "look"),
		assistant(map[string]any{"type": "tool_use", "id": "t1", "name": "Read", "input": map[string]any{"file_path": "/a.png"}}),
		user("r1", []any{map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": []any{
			map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": b64}},
		}}}),
		assistant(text("a black picture")),
	}.write(t, path, false)
	f := Open(path, nil)
	p, err := f.Latest()
	if err != nil {
		t.Fatal(err)
	}
	var r *api.Result
	for _, b := range p.Blocks {
		if b.Kind == api.BlockKindTool {
			r = b.Result
		}
	}
	if r == nil || len(r.Images) != 1 || r.Images[0].W != 4 || r.Images[0].H != 3 || r.Images[0].Data != "" {
		t.Fatalf("the call's result: %+v", r)
	}
	img, data, err := f.Image(r.At, 0)
	if err != nil || !bytes.Equal(data, pic) || img.Mime != "image/png" || img.Data != "" {
		t.Fatalf("Image: %+v %d bytes %v", img, len(data), err)
	}
	if _, _, err := f.Image(r.At, 1); !errors.Is(err, ErrNoImage) {
		t.Errorf("a second picture: %v", err)
	}
	if _, _, err := f.Image(p.Blocks[0].At, 0); !errors.Is(err, ErrNoImage) {
		t.Errorf("not a result: %v", err)
	}
}

func TestPiUnsentImage(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString(pngOf(t, 2, 2, color.White))
	line := raw(map[string]any{"type": "message", "timestamp": "2026-11-09T00:00:00Z", "message": map[string]any{
		"role": "toolResult", "toolCallId": "c1", "content": []any{
			map[string]any{"type": "text", "text": "Read image file [image/png]\n[Current model does not support images. The image will be omitted from this request.]"},
			map[string]any{"type": "image", "data": b64, "mimeType": "image/png"},
		}}})
	b := piBlocks(0, line, Clip, nil)
	if len(b) != 1 || len(b[0].Images) != 1 || !b[0].Images[0].Unsent {
		t.Fatalf("pi's result: %+v", b)
	}
	sent := raw(map[string]any{"type": "message", "message": map[string]any{"role": "toolResult", "toolCallId": "c2", "content": []any{
		map[string]any{"type": "image", "data": b64, "mimeType": "image/png"}}}})
	if b := piBlocks(0, sent, Clip, nil); len(b[0].Images) != 1 || b[0].Images[0].Unsent {
		t.Fatalf("pi's result, sent: %+v", b)
	}
}

// Codex rollout lines, for codexViews.
func cxCall(id string) map[string]any {
	return map[string]any{"type": "response_item", "payload": map[string]any{"type": "custom_tool_call", "call_id": id, "name": "exec", "input": "…"}}
}

func cxOut(t *testing.T, id string, shown ...[]byte) map[string]any {
	return cxSaid(id, "Script completed\nWall time 0.1 seconds\nOutput:\n", shown...)
}

// cxSaid is call id's output, its text said first.
func cxSaid(id, said string, shown ...[]byte) map[string]any {
	out := []any{map[string]any{"type": "input_text", "text": said}}
	for _, s := range shown {
		out = append(out, map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(s), "detail": "high"})
	}
	return map[string]any{"type": "response_item", "payload": map[string]any{"type": "custom_tool_call_output", "call_id": id, "output": out}}
}

// cxWait takes up a script that went on after its call's output.
func cxWait(id, cell string) map[string]any {
	return map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call", "call_id": id, "name": "wait", "arguments": `{"cell_id":"` + cell + `","yield_time_ms":1000}`}}
}

func cxEvent(payload map[string]any) map[string]any {
	return map[string]any{"timestamp": "2026-11-09T00:00:00Z", "type": "event_msg", "payload": payload}
}

func cxView(name string) map[string]any {
	return cxEvent(map[string]any{"type": "item_completed", "item": map[string]any{"type": "ImageView", "id": "exec-" + name, "path": "file:///w/" + name}})
}

// codexRollout writes ls after an earlier script's output (a big line) and gives the record and
// its view_image steps.
func codexRollout(t *testing.T, ls ...map[string]any) (*File, []api.Block) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	// The earlier output as Codex writes it, its payload's type first: a long line, told by its head.
	big := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xff}, 6<<20))
	lines{cxEvent(map[string]any{"type": "task_started"}), cxCall("c0")}.write(t, path, false)
	w, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	w.WriteString(`{"timestamp":"t","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c0","output":[{"type":"input_text","text":"Script completed"},{"type":"input_image","image_url":"data:image/png;base64,` + big + `"}]}}` + "\n")
	w.Close()
	lines(ls).write(t, path, true)
	f := OpenAs(path, Codex, nil)
	p, err := f.Latest()
	if err != nil {
		t.Fatal(err)
	}
	var views []api.Block
	for _, b := range p.Blocks {
		if b.Name == "view_image" && b.Result != nil {
			views = append(views, b)
		}
	}
	return f, views
}

// Codex records a large MCP result as one text block containing the shortened
// JSON. The script's output has the pictures it actually showed, in its own order.
func TestCodexMCPImages(t *testing.T) {
	a, b := pngOf(t, 5, 4, color.Black), pngOf(t, 6, 4, color.White)
	small := pngOf(t, 2, 3, color.Black)
	// Preserve the long event and output lines, in Codex's key order.
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 160, 128))); err != nil {
		t.Fatal(err)
	}
	large := buf.Bytes()
	imageBlock := func(pic []byte, cut int) string {
		data := base64.StdEncoding.EncodeToString(pic)
		if cut > 0 {
			data = fmt.Sprintf("%s…%d chars truncated…%s", data[:cut], len(data)-2*cut, data[len(data)-cut:])
		}
		return `{"type":"image","data":"` + data + `","mimeType":"image/png"}`
	}
	read := func(id, content string) string {
		return `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"exec-` + id + `","server":"ir","tool":"read","result":{"content":[` + content + `]}}}}`
	}
	wrapped := func(id, blocks string) string {
		return read(id, string(raw(text(`{"content":[`+blocks+`]}`))))
	}
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	log := strings.Join([]string{
		string(raw(cxCall("one"))), wrapped("1", imageBlock(large, 32700)),
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"one","output":[{"type":"input_image","image_url":"data:image/png;base64,` + base64.StdEncoding.EncodeToString(large) + `"}]}}`,
		string(raw(cxCall("mixed"))), wrapped("2", imageBlock(a, 40)), read("3", imageBlock(small, 0)),
		string(raw(cxOut(t, "mixed", small, a))),
		string(raw(cxCall("both"))), wrapped("4", imageBlock(a, 40)), wrapped("5", imageBlock(b, 40)),
		string(raw(cxOut(t, "both", b, a))),
		string(raw(cxCall("caption"))), wrapped("6", `{"type":"text","text":"shown"},`+imageBlock(a, 40)),
		string(raw(cxOut(t, "caption", a))),
		string(raw(cxCall("omitted"))), wrapped("7", `{"type":"text","text":"omitted"},`+imageBlock(a, 40)),
		string(raw(cxOut(t, "omitted", b))),
		// The cut removed the end of the data string and part of the next key.
		string(raw(cxCall("broken"))), wrapped("8", `{"type":"image","data":"`+base64.StdEncoding.EncodeToString(a)[:40]+`…100 chars truncated…imeType":"image/png"}`),
		string(raw(cxOut(t, "broken", a, b))),
		// The read finished in the background before the model called wait.
		string(raw(cxCall("bg"))),
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"bg","output":"Script running with cell ID 167\n"}}`,
		wrapped("9", imageBlock(a, 40)), string(raw(cxWait("resume", "167"))),
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"resume","output":[{"type":"input_image","image_url":"data:image/png;base64,` + base64.StdEncoding.EncodeToString(a) + `"}]}}`,
		// Over 1 MiB, the shortened result is wrapped once more.
		string(raw(cxCall("twice"))), wrapped("10", string(raw(text(`{"content":[`+imageBlock(b, 40)+`]}`)))),
		string(raw(cxOut(t, "twice", b))),
	}, "\n")
	if err := os.WriteFile(path, []byte(log+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := OpenAs(path, Codex, nil)
	page, err := f.Latest()
	want := []struct {
		pic     []byte
		caption string
		script  bool
	}{
		{large, "", false}, {a, "", false}, {small, "", false}, {a, "", false}, {b, "", false},
		{a, "shown", false}, {nil, "omitted", false}, {b, "", true}, // the script showed b instead
		{a, "", false}, {b, "", true}, // the other picture in the broken wrapper's output
		{a, "", false}, {b, "", false},
	}
	if err != nil || len(page.Blocks) != len(want) {
		t.Fatalf("MCP reads: %d blocks, %v", len(page.Blocks), err)
	}
	for i, w := range want {
		if (page.Blocks[i].Name == ScriptImages) != w.script {
			t.Fatalf("wrong picture source at %d: %s", i, page.Blocks[i].Name)
		}
		r := page.Blocks[i].Result
		if r == nil || r.Text != w.caption || r.Length != 0 {
			t.Fatalf("read %d: unexpected result text", i+1)
		}
		if w.pic == nil {
			if len(r.Images) != 0 {
				t.Errorf("read %d: unexpected picture", i+1)
			}
			continue
		}
		cfg, _ := png.DecodeConfig(bytes.NewReader(w.pic))
		if len(r.Images) != 1 || r.Images[0].W != cfg.Width || r.Images[0].H != cfg.Height || r.Images[0].Data != "" {
			t.Fatalf("read %d: missing or incorrect preview", i+1)
		}
		if img, data, err := f.Image(r.At, 0); err != nil || img.Mime != "image/png" || !bytes.Equal(data, w.pic) {
			t.Errorf("read %d: %d bytes, %v", i+1, len(data), err)
		}
	}
}

// An exec can return pictures from a remote command or memory without an
// ImageView. The page can start at the output, after all the calls it used.
func TestCodexScriptPictures(t *testing.T) {
	a, b := pngOf(t, 8, 2, color.Black), pngOf(t, 9, 4, color.White)
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	run := cxEvent(map[string]any{"type": "item_completed", "item": map[string]any{"type": "CommandExecution", "id": "cmd", "command": []string{"ir sh mac"}}})
	lines{cxCall("remote"), run, cxOut(t, "remote", a, b), cxCall("background"),
		cxSaid("background", "Script running with cell ID 42\n"), cxWait("resume", "42"), cxView("upload.png")}.write(t, path, false)
	f := OpenAs(path, Codex, nil)
	f.SetUploadSum(func(path string, _ int64) string {
		if path == "/w/upload.png" {
			return fmt.Sprintf("%x", sha256.Sum256(a))
		}
		return ""
	})
	p, err := f.Latest()
	if err != nil || len(p.Blocks) != 3 || p.Blocks[0].Name != "exec_command" || p.Blocks[1].Name != ScriptImages || p.Blocks[2].Name != "view_image" {
		t.Fatalf("unexpected steps: %v, %v", p.Blocks, err)
	}
	check := func(r *api.Result, want ...[]byte) {
		t.Helper()
		if r == nil || len(r.Images) != len(want) {
			t.Fatalf("wrong pictures: %+v", r)
		}
		for i, pic := range want {
			cfg, _ := png.DecodeConfig(bytes.NewReader(pic))
			if m := r.Images[i]; m.W != cfg.Width || m.H != cfg.Height || m.Data != "" {
				t.Fatalf("preview %d: %+v", i, m)
			}
			if _, got, err := f.Image(r.At, i); err != nil || !bytes.Equal(got, pic) {
				t.Fatalf("picture %d: %d bytes, %v", i, len(got), err)
			}
		}
		if _, _, err := f.Image(r.At, len(want)); !errors.Is(err, ErrNoImage) {
			t.Fatalf("unexpected extra picture: %v", err)
		}
	}
	check(p.Blocks[1].Result, a, b)
	out := cxOut(t, "resume", b, a, b)
	out["payload"].(map[string]any)["type"] = "function_call_output"
	lines{out}.write(t, path, true)
	tail, err := f.After(p.End)
	if err != nil || len(tail.Blocks) != 1 || tail.Blocks[0].Name != ScriptImages {
		t.Fatalf("mixed output: %+v, %v", tail.Blocks, err)
	}
	check(tail.Blocks[0].Result, b, b)
	if _, got, err := f.Image(p.Blocks[2].Result.At, 0); err != nil || !bytes.Equal(got, a) {
		t.Fatalf("original view: %d bytes, %v", len(got), err)
	}
}

func TestCodexImageFromScriptOutput(t *testing.T) {
	a, b := pngOf(t, 5, 5, color.Black), pngOf(t, 6, 4, color.White)
	run := cxEvent(map[string]any{"type": "item_completed", "item": map[string]any{"type": "CommandExecution", "id": "x", "command": []string{"true"}, "status": "completed"}})

	// One viewed, one shown: the page has its size, the picture its bytes.
	f, v := codexRollout(t, cxCall("c1"), run, cxView("a.png"), cxOut(t, "c1", a))
	if len(v) != 1 || len(v[0].Result.Images) != 1 || v[0].Result.Images[0].W != 5 {
		t.Fatalf("on the page: %+v", v)
	}
	if img, data, err := f.Image(v[0].Result.At, 0); err != nil || !bytes.Equal(data, a) || img.Mime != "image/png" {
		t.Errorf("one viewed, one shown: %+v %d bytes %v", img, len(data), err)
	}

	// Not told: neither on the page, nor by Image.
	yielded := cxSaid("c1", "Script running with cell ID 7\nWall time 1.0 seconds\nOutput:\n")
	none := map[string][]map[string]any{
		"no wait before turn end": {cxCall("c1"), yielded, cxView("a.png"), cxEvent(map[string]any{"type": "task_complete"})},
		"viewed, not shown":       {cxCall("c1"), cxView("a.png"), cxView("b.png"), cxOut(t, "c1", a)},
		"shown, not viewed":       {cxCall("c1"), cxView("a.png"), cxOut(t, "c1", a, b)},
		// Another call ran at once: whose the view was is unclear (the review, 2026-11-09).
		"two calls open":    {cxCall("c1"), cxCall("c2"), cxView("a.png"), cxOut(t, "c2", b), cxOut(t, "c1", a)},
		"a call in between": {cxCall("c1"), cxView("a.png"), cxCall("c2"), cxOut(t, "c1", a)},
		// The turn ended without the script's output: it will never come.
		"turn over": {cxCall("c1"), cxView("a.png"), cxEvent(map[string]any{"type": "turn_aborted"})},
		// A long line not told by its head (its keys in another order): the turn is not told.
		"a long line unread": {cxCall("c1"), cxOut(t, "c1", bytes.Repeat([]byte{1}, 128<<10)), cxCall("c2"), cxView("a.png"), cxOut(t, "c2", a)},
		// A script went on after its output (yielded) while another call viewed a picture.
		"a script running": {cxCall("c1"), cxSaid("c1", "Script running with cell ID 1\nWall time 1.0 seconds\nOutput:\n"), cxCall("c2"), cxView("a.png"), cxOut(t, "c2", b)},
	}
	for name, ls := range none {
		f, v := codexRollout(t, ls...)
		if len(v) == 0 {
			t.Fatalf("%s: no view_image", name)
		}
		for _, s := range v {
			if len(s.Result.Images) != 0 {
				t.Errorf("%s: on the page: %+v", name, s.Result.Images)
			}
			if _, _, err := f.Image(s.Result.At, 0); !errors.Is(err, ErrNoImage) {
				t.Errorf("%s: Image: %v", name, err)
			}
		}
	}

	// A wait takes up the script that went on: the view is its, the wait's output shows it.
	told := map[string][]map[string]any{
		"view before yield": {cxCall("c1"), cxView("a.png"), yielded, cxWait("w1", "7"), cxOut(t, "w1", a)},
		"wait yields again": {cxCall("c1"), yielded, cxView("a.png"), cxWait("w1", "7"), cxSaid("w1", "Script running with cell ID 7\n"), cxWait("w2", "7"), cxOut(t, "w2", a)},
		"taken up by wait":  {cxCall("c1"), yielded, cxWait("w1", "7"), cxView("a.png"), cxOut(t, "w1", a)},
		"one ended before":  {cxCall("c1"), yielded, cxWait("w1", "7"), cxOut(t, "w1"), cxCall("c2"), cxView("a.png"), cxOut(t, "c2", a)},
	}
	for name, ls := range told {
		f, v := codexRollout(t, ls...)
		if _, data, err := f.Image(v[0].Result.At, 0); err != nil || !bytes.Equal(data, a) || len(v[0].Result.Images) != 1 {
			t.Errorf("%s: %d bytes %v, on the page %+v", name, len(data), err, v[0].Result.Images)
		}
	}

	// The script still runs: on the page as it is, to be asked again.
	f, v = codexRollout(t, cxCall("c1"), cxView("a.png"))
	if len(v[0].Result.Images) != 1 || v[0].Result.Images[0].W != 0 {
		t.Errorf("not yet, on the page: %+v", v[0].Result.Images)
	}
	if _, _, err := f.Image(v[0].Result.At, 0); !errors.Is(err, ErrNotYet) {
		t.Errorf("not yet: %v", err)
	}
	// Once written, the next page tells it.
	lines{cxOut(t, "c1", a)}.write(t, f.Path(), true)
	p, _ := f.Latest()
	for _, s := range p.Blocks {
		if s.Name == "view_image" && (len(s.Result.Images) != 1 || s.Result.Images[0].W != 5) {
			t.Errorf("written since: %+v", s.Result.Images)
		}
	}
}

// A script can show its pictures in a different order, or omit a view. Even with identical
// dimensions, each preview must show the bytes recorded for that upload.
func TestCodexViewsOfUploads(t *testing.T) {
	a := pngOf(t, 7, 3, color.Black)
	b := pngOf(t, 7, 3, color.White)
	f, views := codexRollout(t, cxCall("c1"), cxView("a%20(1).png"), cxView("b.png"), cxView("c.png"))
	sums := map[string]string{
		"/w/a (1).png": fmt.Sprintf("%x", sha256.Sum256(a)),
		"/w/b.png":     fmt.Sprintf("%x", sha256.Sum256(b)),
		"/w/c.png":     fmt.Sprintf("%x", sha256.Sum256(pngOf(t, 7, 3, color.Transparent))),
	}
	f.SetUploadSum(func(path string, _ int64) string { return sums[path] })
	if len(views) != 3 || !strings.Contains(views[0].Input, "a (1).png") {
		t.Fatalf("view paths: %+v", views)
	}
	for _, v := range views {
		if _, _, err := f.Image(v.Result.At, 0); !errors.Is(err, ErrNotYet) {
			t.Fatalf("pending view: %v", err)
		}
	}
	lines{cxOut(t, "c1", b, a)}.write(t, f.Path(), true)
	p, err := f.Latest()
	// Only the earlier script in the fixture has pictures of its own.
	if err != nil || len(p.Blocks) != 4 || p.Blocks[0].Name != ScriptImages {
		t.Fatalf("views: %d, %v", len(p.Blocks), err)
	}
	for i, want := range [][]byte{a, b, nil} {
		r := p.Blocks[i+1].Result
		_, data, err := f.Image(r.At, 0)
		if want == nil {
			if len(r.Images) != 0 || !errors.Is(err, ErrNoImage) {
				t.Errorf("viewed but not shown: %+v %v", r, err)
			}
			continue
		}
		if len(r.Images) != 1 || r.Images[0].W != 7 || r.Images[0].Data != "" || err != nil || !bytes.Equal(data, want) {
			t.Errorf("view %d: %+v, %d bytes, %v", i, r, len(data), err)
		}
	}
}

func TestCodexViewWhileAnotherCellRuns(t *testing.T) {
	a := pngOf(t, 5, 3, color.Black)
	b := pngOf(t, 5, 3, color.White)
	f, views := codexRollout(t, cxCall("bg"), cxSaid("bg", "Script running with cell ID 32\n"),
		cxCall("first"), cxView("a.png"), cxOut(t, "first", a),
		cxCall("second"), cxView("other.png"), cxOut(t, "second", b))
	f.SetUploadSum(func(path string, _ int64) string {
		if path == "/w/a.png" {
			return fmt.Sprintf("%x", sha256.Sum256(a))
		}
		return ""
	})
	if len(views) != 2 {
		t.Fatalf("views: %d", len(views))
	}
	if _, data, err := f.Image(views[0].Result.At, 0); err != nil || !bytes.Equal(data, a) {
		t.Fatalf("verified upload: %v, %d bytes", err, len(data))
	}
	if _, _, err := f.Image(views[1].Result.At, 0); !errors.Is(err, ErrNoImage) {
		t.Fatalf("unverified view: %v", err)
	}
}

// Local (non-upload) multi-image script outputs fall back to positional matching when counts
// match, while verified uploads still match by SHA-256 even when reordered.
func TestCodexViewsLocalPositionalFallback(t *testing.T) {
	a := pngOf(t, 5, 3, color.Black)
	b := pngOf(t, 6, 4, color.White)
	c := pngOf(t, 7, 5, color.Transparent)

	// Pure local files (e.g. extracted from a zip or generated on disk): matched in order.
	f, views := codexRollout(t, cxCall("c1"), cxView("a.png"), cxView("b.png"), cxOut(t, "c1", a, b))
	if len(views) != 2 {
		t.Fatalf("views: %d", len(views))
	}
	for i, want := range [][]byte{a, b} {
		if len(views[i].Result.Images) != 1 {
			t.Fatalf("view %d missing image metadata: %+v", i, views[i].Result)
		}
		if _, data, err := f.Image(views[i].Result.At, 0); err != nil || !bytes.Equal(data, want) {
			t.Fatalf("view %d: %d bytes, %v", i, len(data), err)
		}
	}

	// Mixed upload + local files: upload matches by SHA-256 first, remaining locals match by order.
	f, views = codexRollout(t, cxCall("c1"), cxView("up.png"), cxView("loc1.png"), cxView("loc2.png"))
	f.SetUploadSum(func(path string, _ int64) string {
		if path == "/w/up.png" {
			return fmt.Sprintf("%x", sha256.Sum256(a))
		}
		return ""
	})
	lines{cxOut(t, "c1", b, a, c)}.write(t, f.Path(), true)
	p, err := f.Latest()
	// Only the earlier script in the fixture has pictures of its own.
	if err != nil || len(p.Blocks) != 4 || p.Blocks[0].Name != ScriptImages {
		t.Fatalf("mixed views: %d, %v", len(p.Blocks), err)
	}
	for i, want := range [][]byte{a, b, c} {
		r := p.Blocks[i+1].Result
		if _, data, err := f.Image(r.At, 0); err != nil || !bytes.Equal(data, want) {
			t.Fatalf("mixed view %d: %d bytes, %v", i, len(data), err)
		}
	}
}

// Parallel direct view_image tool calls match their own outputs by call_id (or unique path),
// regardless of completion order or concurrent calls.
func TestCodexParallelDirectViewImageCalls(t *testing.T) {
	a := pngOf(t, 5, 3, color.Black)
	b := pngOf(t, 6, 4, color.White)
	c := pngOf(t, 7, 5, color.Transparent)
	fnCall := func(id, path string) map[string]any {
		return map[string]any{"type": "response_item", "payload": map[string]any{
			"type": "function_call", "call_id": id, "name": "view_image",
			"arguments": `{"path":"` + path + `"}`,
		}}
	}
	fnOut := func(id string, img []byte) map[string]any {
		return map[string]any{"type": "response_item", "payload": map[string]any{
			"type": "function_call_output", "call_id": id,
			"output": []any{map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(img)}},
		}}
	}
	iv := func(id, path string) map[string]any {
		return cxEvent(map[string]any{"type": "item_completed", "item": map[string]any{"type": "ImageView", "id": id, "path": path}})
	}

	// call_1 matched by item.id == call_id; call_2 output arrives before ImageView;
	// call_3 has a synthetic item.id and matches via unique path from function_call arguments.
	f, views := codexRollout(t,
		fnCall("call_1", "/work/1.png"),
		fnCall("call_2", "/work/2.png"),
		fnCall("call_3", "/work/3.png"),
		iv("call_1", "/work/1.png"),
		fnOut("call_2", b),
		iv("call_2", "/work/2.png"),
		iv("iv-other", "/work/3.png"),
		fnOut("call_3", c),
		fnOut("call_1", a),
	)
	if len(views) != 3 {
		t.Fatalf("parallel views: %d", len(views))
	}
	for i, want := range [][]byte{a, b, c} {
		if len(views[i].Result.Images) != 1 {
			t.Fatalf("parallel view %d missing image: %+v", i, views[i].Result)
		}
		if _, data, err := f.Image(views[i].Result.At, 0); err != nil || !bytes.Equal(data, want) {
			t.Fatalf("parallel view %d: %d bytes, %v", i, len(data), err)
		}
	}
}

func TestPicturesHeadEscaped(t *testing.T) {
	// A writer may escape base64's slashes: the head is read all the same.
	b64 := base64.StdEncoding.EncodeToString(pngOf(t, 7, 3, color.White))
	esc := strings.ReplaceAll(b64, "/", `\/`)
	content := json.RawMessage(`[{"type":"image","data":"` + esc + `","mimeType":"image/png"}]`)
	got := pictures(content, false)
	if len(got) != 1 || got[0].W != 7 || got[0].H != 3 || got[0].Data != "" {
		t.Fatalf("escaped: %+v", got)
	}
	if got := pictures(content, true); len(got) != 1 || got[0].Data != b64 {
		t.Fatalf("escaped, whole: %+v", got)
	}
	if pictures(json.RawMessage(`[{"type":"text","text":"no pictures"}]`), false) != nil {
		t.Error("text only")
	}
}

func TestCodexStepAsCodexWrites(t *testing.T) {
	// As Codex writes them: its keys in its order, a script's output an array or a string.
	for line, want := range map[string]codexStepLine{
		`{"timestamp":"t","ordinal":3,"type":"response_item","payload":{"type":"custom_tool_call_output","id":"x","call_id":"c1","output":[{"type":"input_text","text":"Script running with cell ID 13\nWall time 1.0 seconds\nOutput:\n"}]}}`: {kind: codexOutput, call: "c1", yielded: "13"},
		`{"timestamp":"t","type":"response_item","payload":{"type":"function_call_output","call_id":"w1","output":"Script running with cell ID 11\nWall time 1.0 seconds\nOutput:\n"}}`:                                                        {kind: codexOutput, call: "w1", yielded: "11"},
		`{"timestamp":"t","type":"response_item","payload":{"type":"function_call_output","call_id":"w1","output":"Script completed\nOutput:\n"}}`:                                                                                             {kind: codexOutput, call: "w1"},
		`{"timestamp":"t","type":"response_item","payload":{"type":"function_call","name":"wait","arguments":"{\"cell_id\":\"13\",\"yield_time_ms\":1000}","call_id":"w2"}}`:                                                                   {kind: codexCall, call: "w2", cell: "13"},
		`{"timestamp":"t","type":"response_item","payload":{"type":"reasoning","summary":[],"encrypted_content":"…"}}`:                                                                                                                         {},
		`{"timestamp":"t","type":"response_item","payload":{"type":"function_call","name":"view_image","arguments":"{\"path\":\"/work/a.png\"}","call_id":"v1"}}`:                                                                              {kind: codexCall, call: "v1", view: true, path: "/work/a.png"},
		`{"timestamp":"t","type":"event_msg","payload":{"type":"item_completed","item":{"type":"ImageView","id":"exec-1","path":"/a.png"}}}`:                                                                                                   {kind: codexView, call: "exec-1", path: "/a.png"},
		`{"timestamp":"t","type":"event_msg","payload":{"type":"task_complete","turn_id":"x"}}`:                                                                                                                                                {kind: codexEnd},
	} {
		if got := codexStep([]byte(line), true); got != want {
			t.Errorf("%s:\n got %+v\nwant %+v", line[:80], got, want)
		}
		// Told by its head alone, as a long line is, the same.
		if got := codexStep([]byte(line[:min(len(line), 400)]), false); got != want && want.kind != codexView && want.kind != codexEnd {
			t.Errorf("by its head %s:\n got %+v\nwant %+v", line[:80], got, want)
		}
	}
	// Long lines told by their head: a compacted history is nothing; a line whose kind is not
	// told may be a call, so the turn is lost.
	for head, want := range map[string]int{
		`{"timestamp":"t","ordinal":9,"type":"compacted","payload":{"message":"","replacement_history":[`:                                codexOther,
		`{"timestamp":"t","type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","aggregated_output":"`: codexOther,
		`{"timestamp":"t","type":"response_item","payload":{"id":"x","type":"custom_tool_call_output","call_id":"c","output":[`:          codexLost,
		`{"payload":{"call_id":"c","output":[{"text":"`:                                                                                  codexLost,
	} {
		if got := codexStep([]byte(head), false); got.kind != want {
			t.Errorf("long %s: %+v, want kind %d", head[:60], got, want)
		}
	}
}
