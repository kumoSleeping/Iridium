package transcript

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/passthrough"
)

// Codex is codex-cli's rollout format (Rhodium §6.4, §7.7; 0.162.1–0.165.0): one
// {timestamp, type, payload} per line. The conversation comes from event_msg lines.
// response_item also carries Iridium updates and the pictures shown by scripts.
var Codex Format = codexBlocks

// ScriptImages groups pictures that a Codex script returned without a separate
// tool result. It is not an additional call in the live agent's step count.
const ScriptImages = "script_images"

func scriptBlocks(off, t int64, images []api.Image) []api.Block {
	id := fmt.Sprintf("script-images-%d", off)
	return []api.Block{
		{At: fmt.Sprintf("%d.0", off), Time: t, Kind: api.BlockKindTool, ID: id, Name: ScriptImages, Input: "{}"},
		{At: fmt.Sprintf("%d.1", off), Time: t, Kind: api.BlockKindResult, ID: id, Images: images},
	}
}

type codexLine struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		Type    string          `json:"type"`
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
		Item    json.RawMessage `json:"item"`
	} `json:"payload"`
}

type codexResult struct {
	Content json.RawMessage `json:"content"`
	IsError bool            `json:"isError"`
}

type codexItem struct {
	Type     string          `json:"type"`
	ID       string          `json:"id"`
	ClientID string          `json:"client_id"`
	Content  json.RawMessage `json:"content"`
	Summary  []string        `json:"summary_text"`
	Status   string          `json:"status"`
	// CommandExecution
	Command []string `json:"command"`
	Output  string   `json:"aggregated_output"`
	// FileChange: by path
	Changes map[string]json.RawMessage `json:"changes"`
	Stdout  string                     `json:"stdout"`
	Stderr  string                     `json:"stderr"`
	// McpToolCall
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Result    *codexResult    `json:"result"`
	Error     json.RawMessage `json:"error"`
	// ImageView
	Path string `json:"path"`
	// Extension
	Kind    string `json:"kind"`
	Query   string `json:"query"`
	Results []struct {
		Title string `json:"title"`
		URL   string `json:"url"`
	} `json:"results"`
	// SubAgentActivity
	AgentPath string `json:"agent_path"`
}

func codexTime(stamp string) int64 {
	if ts, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
		return ts.UnixMilli()
	}
	return 0
}

func codexBlocks(off int64, raw []byte, max int, sources Sources) []api.Block {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var l codexLine
	if trimmed[0] != '{' || json.Unmarshal(raw, &l) != nil {
		text, n := clip(string(raw), max)
		return []api.Block{{At: fmt.Sprintf("%d.0", off), Kind: api.BlockKindSystem, Event: api.SystemEventUnreadable, Text: text, Length: n}}
	}
	var blocks []api.Block
	t := codexTime(l.Timestamp)
	add := func(b api.Block) {
		b.At = fmt.Sprintf("%d.%d", off, len(blocks))
		b.Time = t
		blocks = append(blocks, b)
	}
	if l.Type == "response_item" {
		// Index candidate outputs without copying their (potentially huge) pixels.
		// Only the file reader can tell which pictures already belong to a tool.
		if (l.Payload.Type == "custom_tool_call_output" || l.Payload.Type == "function_call_output") && bytes.Contains(raw, []byte(`"input_image"`)) {
			return scriptBlocks(off, t, nil)
		}
		if l.Payload.Type == "message" && l.Payload.Role == "developer" {
			var parts []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			_ = json.Unmarshal(l.Payload.Content, &parts)
			var out []string
			for _, p := range parts {
				if (p.Type == "input_text" || p.Type == "text") && p.Text != "" {
					out = append(out, p.Text)
				}
			}
			text := strings.TrimSpace(strings.Join(out, "\n\n"))
			if strings.HasPrefix(text, "<update ") || strings.HasPrefix(text, "<prompt-now ") {
				add(api.Block{Kind: api.BlockKindSystem, Event: api.SystemEventIridium, Text: text})
				return blocks
			}
		}
		return nil
	}
	if l.Type != "event_msg" {
		return nil
	}
	switch l.Payload.Type {
	case "turn_aborted":
		add(api.Block{Kind: api.BlockKindSystem, Event: api.SystemEventInterrupted})
		return blocks
	case "item_completed":
	default:
		return nil
	}
	var it codexItem
	if json.Unmarshal(l.Payload.Item, &it) != nil {
		return nil
	}
	call := func(name string, input any, result string, failed bool, images ...api.Image) {
		b, _ := json.Marshal(input)
		in, n := formatToolInput(b, max)
		add(api.Block{Kind: api.BlockKindTool, ID: it.ID, Name: name, Input: in, Length: n})
		text, m := clip(result, max)
		add(api.Block{Kind: api.BlockKindResult, ID: it.ID, Text: text, Length: m, Error: failed, Images: images})
	}
	failed := it.Status != "" && it.Status != "completed"
	switch it.Type {
	case "UserMessage":
		text := strings.Join(texts(it.Content), "\n\n")
		if strings.TrimSpace(text) == "" {
			break
		}
		b := api.Block{Kind: api.BlockKindUser, Text: text, ID: it.ClientID}
		if sources != nil && it.ClientID != "" {
			if terminal, tag, ok := sources(it.ClientID); ok {
				fromSource(&b, text, terminal, tag)
			}
		}
		add(b)
	case "AgentMessage":
		// Its text blocks are of type "Text".
		var items []struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(it.Content, &items)
		var said []string
		for _, i := range items {
			said = append(said, i.Text)
		}
		if text := strings.Join(said, ""); strings.TrimSpace(text) != "" {
			add(api.Block{Kind: api.BlockKindAssistant, Text: text})
		}
	case "Reasoning":
		if text := strings.Join(it.Summary, "\n\n"); strings.TrimSpace(text) != "" {
			c, n := clip(text, max)
			add(api.Block{Kind: api.BlockKindThinking, Text: c, Length: n})
		}
	case "ContextCompaction":
		add(api.Block{Kind: api.BlockKindSystem, Event: api.SystemEventCompact})
	case "CommandExecution":
		// What ran: the last of `bash -lc`'s words.
		cmd := ""
		if len(it.Command) > 0 {
			cmd = it.Command[len(it.Command)-1]
		}
		call("exec_command", map[string]any{"command": cmd}, it.Output, failed)
	case "FileChange":
		paths := make([]string, 0, len(it.Changes))
		for p := range it.Changes {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		changes := []map[string]any{}
		for _, p := range paths {
			c := map[string]any{}
			_ = json.Unmarshal(it.Changes[p], &c)
			c["path"] = p
			changes = append(changes, c)
		}
		call("apply_patch", map[string]any{"changes": changes}, it.Stdout+it.Stderr, failed)
	case "McpToolCall":
		args := any(map[string]any{})
		if len(it.Arguments) > 0 && string(it.Arguments) != "null" {
			args = it.Arguments
		}
		result := it.Result.read(max < 0)
		if result.text == "" && len(it.Error) > 0 && string(it.Error) != "null" {
			result.text = string(it.Error)
		}
		name := "mcp__" + it.Server + "__" + it.Tool
		if n, ok := passthrough.ServerTool(it.Server, it.Tool); ok {
			name = n
		}
		call(name, args, result.text, failed || result.failed, result.images...)
	case "ImageView":
		// The picture is not on this line: the output of the script that viewed it has it
		// (codexViews). Its type by its name, till it is read.
		path := codexImagePath(it.Path)
		call("view_image", map[string]any{"path": path}, "", false, api.Image{Mime: mime.TypeByExtension(strings.ToLower(filepath.Ext(path))), Later: true})
	case "Extension":
		// Its web search; other kinds (clock.sleep...) are not the conversation.
		if it.Kind != "web.search" {
			break
		}
		var found []string
		for _, r := range it.Results {
			found = append(found, strings.TrimSpace(r.Title+" "+r.URL))
		}
		call("web_search", map[string]any{"query": it.Query}, strings.Join(found, "\n"), false)
	case "SubAgentActivity":
		// A subagent it started is its spawn_agent; their later back and forth is no call.
		if it.Kind == "started" {
			call("spawn_agent", map[string]any{"agent_path": it.AgentPath}, "", false)
		}
	}
	return blocks
}

// Codex can write a large MCP result as one text block containing the
// serialized result with its middle cut out, and one over 1 MiB as such a
// block within another. The cut can span several blocks, so only the part
// before it identifies the picture.
type codexWrapped struct {
	text   string
	failed bool
	images []api.Image
	prefix string
}

// Both the MCP step and the script output matcher must see the same pictures.
func (r *codexResult) read(keep bool) *codexWrapped {
	if r == nil {
		return &codexWrapped{}
	}
	if result := r.wrapped(keep); result != nil {
		result.failed = result.failed || r.IsError
		return result
	}
	return &codexWrapped{text: joined(r.Content), failed: r.IsError, images: pictures(r.Content, keep)}
}

func (r *codexResult) wrapped(keep bool) *codexWrapped {
	if r == nil || !bytes.Contains(r.Content, []byte(" chars truncated")) {
		return nil
	}
	var outer []struct{ Type, Text string }
	if json.Unmarshal(r.Content, &outer) != nil || len(outer) != 1 || outer[0].Type != "text" {
		return nil
	}
	s := outer[0].Text
	if !strings.HasPrefix(s, `{"content":[`) || !strings.Contains(s, " chars truncated…") {
		return nil
	}
	var inner codexResult
	if json.Unmarshal([]byte(s), &inner) == nil {
		if out := inner.wrapped(keep); out != nil {
			out.failed = out.failed || inner.IsError
			return out
		}
	}
	if !strings.Contains(s, `"type":"image"`) {
		return nil
	}
	d := json.NewDecoder(strings.NewReader(s))
	for range 3 { // { "content" [
		_, _ = d.Token()
	}
	var out codexWrapped
	var words []string
	var cut api.Image
	count := 0
	for d.More() {
		start := d.InputOffset()
		var block passthrough.Block
		err := d.Decode(&block)
		if err != nil {
			// Only the start of the image block survived.
			tail := strings.TrimLeft(s[start:], ", \n\r\t")
			if !strings.HasPrefix(tail, `{"type":"image"`) {
				break
			}
			block.Type = "image"
			tail, _, _ = strings.Cut(tail, "…")
			_, block.Data, _ = strings.Cut(tail, `"data":"`)
			block.Data, _, _ = strings.Cut(block.Data, `"`)
		}
		switch block.Type {
		case "text":
			if block.Text != nil {
				words = append(words, *block.Text)
			}
		case "image":
			count++
			before, _, shortened := strings.Cut(block.Data, "…")
			img := api.Image{Mime: block.MIME}
			sized(&img, before)
			if shortened || err != nil {
				out.prefix, cut = before, img
			} else if before != "" {
				if keep {
					img.Data = before
				}
				out.images = append(out.images, img)
			}
		}
		if err != nil {
			break
		}
	}
	if count == 0 {
		return nil
	}
	if count == 1 && out.prefix != "" {
		cut.Later = true
		out.images = []api.Image{cut}
	} else {
		out.prefix = ""
	}
	out.text = strings.Join(words, "\n\n")
	if _, err := d.Token(); err == nil { // ]
		for d.More() {
			key, err := d.Token()
			var value json.RawMessage
			if err != nil || d.Decode(&value) != nil {
				break
			}
			if key == "isError" {
				out.failed = string(value) == "true"
			}
		}
	}
	return &out
}

// CodexHome is $CODEX_HOME in env, else ~/.codex.
func CodexHome(env []string) string {
	if d := getenv(env, "CODEX_HOME"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

// FindCodex is the rollout of thread id under home's sessions (or archived_sessions); "" if none
// yet: Codex writes it at the first turn.
func FindCodex(home, id string) (string, error) {
	if !validID(id) {
		return "", fmt.Errorf("transcript: not a thread id: %q", id)
	}
	for _, dir := range []string{"sessions", "archived_sessions"} {
		m, err := filepath.Glob(filepath.Join(home, dir, "*", "*", "*", "rollout-*-"+id+".jsonl"))
		if err != nil {
			return "", err
		}
		if len(m) > 0 {
			return m[0], nil
		}
		if m, _ = filepath.Glob(filepath.Join(home, dir, "rollout-*-"+id+".jsonl")); len(m) > 0 {
			return m[0], nil
		}
	}
	return "", nil
}

// CodexThreadTime is when thread id was made, for a UUIDv7 (Codex's thread ids): its first 48
// bits are Unix milliseconds. ok false for any other id (an older Codex's).
func CodexThreadTime(id string) (t time.Time, ok bool) {
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' || id[14] != '7' || !validID(id) {
		return time.Time{}, false
	}
	ms, err := strconv.ParseInt(id[:8]+id[9:13], 16, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.UnixMilli(ms), true
}

func getenv(env []string, k string) string {
	v := ""
	for _, kv := range env {
		if s, ok := strings.CutPrefix(kv, k+"="); ok {
			v = s
		}
	}
	return v
}

// Codex writes file URLs for ImageView, but can also give a plain path. Only
// unescape URLs: a percent sign in a plain filename is literal.
func codexImagePath(path string) string {
	escaped, ok := strings.CutPrefix(path, "file://")
	if !ok {
		return path
	}
	if decoded, err := url.PathUnescape(escaped); err == nil {
		return decoded
	}
	return escaped
}

// A Codex script calls view_image, then shows pictures with image(). ImageView events
// name the files in completion order. Direct view_image tool calls bind to their own
// call_id; script views stay together until the script's output arrives, including a
// wait taking up a yielded script.
type codexViews struct {
	end       int64
	open      map[string]codexOpen
	running   map[string][]codexRead // running cells, including those with no views yet
	last      string
	pending   []codexRead
	viewCalls map[string]string      // open/seen direct view_image call_id -> normalized path
	byCall    map[string][]codexRead // ImageViews bound to a specific call_id awaiting its output
	outByCall map[string]codexShot   // outputs of direct view_image calls arrived before ImageView
	shots     map[int64]codexShot
	// A long line may have hidden another call or output in this turn.
	lost bool
}

type codexOpen struct {
	cell   string // the cell a wait resumes
	script bool   // exec or wait
}

type codexRead struct {
	inline []string // checksums of pictures already present on a complete MCP result
	prefix string   // surviving base64 of a shortened MCP picture
	off    int64
	verify bool
	path   string
	time   int64
}

// A script's output line, shared by its views until first read. Then each
// matching view keeps just its picture's index and metadata, never its bytes.
type codexShot struct {
	pending bool // its output has not been matched yet
	at      int64
	n       int
	views   []codexRead
	index   int
	info    api.Image
	extra   []api.Image // script output previews, in display order
	indices []int       // their original positions on the output line
}

// read reads the rollout on from c.end to size.
func (c *codexViews) read(r io.ReaderAt, size int64, outputs map[int64]int64) error {
	if c.end >= size {
		return nil
	}
	if c.shots == nil {
		c.shots = map[int64]codexShot{}
		c.open = map[string]codexOpen{}
		c.running = map[string][]codexRead{}
		c.viewCalls = map[string]string{}
		c.byCall = map[string][]codexRead{}
		c.outByCall = map[string]codexShot{}
	}
	br := bufio.NewReaderSize(io.NewSectionReader(r, c.end, size-c.end), 64<<10)
	for c.end < size {
		head, n, err := lineHead(br)
		if err != nil {
			return err
		}
		// Complete and shortened MCP pictures can both exceed headLine.
		prefix := head[:min(len(head), 1024)]
		if n > len(head) && bytes.Contains(prefix, []byte(`"type":"item_completed"`)) &&
			bytes.Contains(prefix, []byte(`"McpToolCall"`)) {
			head = make([]byte, n)
			if _, err := r.ReadAt(head, c.end); err != nil {
				return err
			}
		}
		_, pictures := outputs[c.end]
		c.step(codexStep(head, len(head) == n), c.end, n, pictures)
		c.end += int64(n) + 1
	}
	return nil
}

// step takes in line l, at (n bytes long).
func (c *codexViews) step(l codexStepLine, at int64, n int, pictures bool) {
	switch l.kind {
	case codexLost:
		for cell := range c.running {
			c.running[cell] = nil
		}
		c.pending = nil
		c.lost = true
	case codexEnd:
		clear(c.open)
		clear(c.running)
		clear(c.viewCalls)
		clear(c.byCall)
		clear(c.outByCall)
		c.pending, c.last, c.lost = nil, "", false
	case codexCall:
		c.pending = nil // another call began before the output
		c.open[l.call], c.last = codexOpen{cell: l.cell, script: l.exec || l.cell != ""}, l.call
		if l.view {
			c.viewCalls[l.call] = l.path
		}
	case codexView:
		v := codexRead{off: at, path: l.path, time: l.time, prefix: l.prefix}
		if l.inline != nil {
			for _, img := range l.inline.images {
				if sum := imageSum(img); sum != "" {
					v.inline = append(v.inline, sum)
				}
			}
			if len(v.inline) == 0 {
				return
			}
		}
		if callID := c.matchViewCall(l); callID != "" {
			if out, ok := c.outByCall[callID]; ok {
				out.views, out.pending = []codexRead{v}, true
				c.shots[at] = out
				delete(c.outByCall, callID)
				delete(c.viewCalls, callID)
			} else {
				c.byCall[callID] = append(c.byCall[callID], v)
			}
			return
		}
		// A view can finish between a script yielding and the next wait.
		if !c.lost && len(c.open) == 0 && len(c.running) == 1 {
			for cell := range c.running {
				c.running[cell] = append(c.running[cell], v)
			}
			return
		}
		call, open := c.open[c.last]
		if c.lost || !open || len(c.open) != 1 {
			c.pending, c.last = nil, ""
			return
		}
		// With another cell running, only a checksum or MCP prefix
		// can identify this view in the foreground call's output.
		_, running := c.running[call.cell]
		alone := call.cell == "" && len(c.running) == 0 || running && len(c.running) == 1
		v.verify = !alone
		c.pending = append(c.pending, v)
	case codexOutput:
		views := c.byCall[l.call]
		if len(views) > 0 {
			delete(c.byCall, l.call)
			delete(c.viewCalls, l.call)
		} else if _, isView := c.viewCalls[l.call]; isView {
			c.outByCall[l.call] = codexShot{at: at, n: n}
		}
		call := c.open[l.call]
		delete(c.open, l.call)
		if l.call == c.last {
			views, c.pending = append(views, c.pending...), nil
		}
		if call.cell != "" {
			views = append(c.running[call.cell], views...)
			delete(c.running, call.cell)
		}
		if l.yielded != "" && !pictures {
			// A script can yield again before showing any of its pictures.
			c.running[l.yielded] = views
			return
		}
		if l.yielded != "" {
			c.running[l.yielded] = nil
		}
		s := codexShot{at: at, n: n, views: views, pending: true}
		if call.script && pictures {
			c.shots[at] = s
		}
		for _, v := range views {
			if len(v.inline) == 0 {
				c.shots[v.off] = s
			}
		}
	}
}

// matchViewCall resolves an ImageView directly to its tool call_id when Codex reports the
// call_id on item.id, or when a unique direct view_image call matches its path.
func (c *codexViews) matchViewCall(l codexStepLine) string {
	if l.call != "" {
		if _, ok := c.open[l.call]; ok {
			return l.call
		}
		if _, ok := c.outByCall[l.call]; ok {
			return l.call
		}
	}
	if l.path != "" {
		found := ""
		for id, p := range c.viewCalls {
			if p != l.path || len(c.byCall[id]) > 0 {
				continue
			}
			if found != "" {
				return ""
			}
			found = id
		}
		return found
	}
	return ""
}

// codexWhere locates a view's picture or the unclaimed images in a
// script output. Each output is matched only once, whichever page opens first.
// f.mu is held.
func (f *File) codexWhere(r io.ReaderAt, e entry) (codexShot, error) {
	if f.views == nil {
		f.views = &codexViews{}
	}
	c := f.views
	if err := c.read(r, f.size, f.outputs); err != nil {
		return codexShot{}, err
	}
	s, ok := c.shots[e.off]
	if ok && s.pending {
		if err := c.match(r, s, f.uploadSum); err != nil {
			return codexShot{}, err
		}
		s, ok = c.shots[e.off]
	}
	if ok {
		return s, nil
	}
	same := func(v codexRead) bool { return v.off == e.off }
	if slices.ContainsFunc(c.pending, same) {
		return codexShot{}, ErrNotYet
	}
	for _, groups := range []map[string][]codexRead{c.byCall, c.running} {
		for _, views := range groups {
			if slices.ContainsFunc(views, same) {
				return codexShot{}, ErrNotYet
			}
		}
	}
	return codexShot{}, ErrNoImage
}

func imageSum(img api.Image) string {
	h := sha256.New()
	if _, err := io.Copy(h, base64.NewDecoder(base64.StdEncoding, strings.NewReader(img.Data))); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Match uploads by SHA-256 and shortened MCP pictures by their surviving
// base64. Only ordinary unverified views can fall back to positional order.
func (c *codexViews) match(r io.ReaderAt, s codexShot, uploadSum func(string, int64) string) error {
	ambiguousCell := slices.ContainsFunc(s.views, func(v codexRead) bool { return v.verify })
	bySum := make(map[string][]int64)
	inline := make(map[string]int)
	var prefixes, leftViews []codexRead
	for _, v := range s.views {
		if len(v.inline) > 0 {
			for _, sum := range v.inline {
				inline[sum]++
			}
			continue
		}
		if v.prefix != "" {
			prefixes = append(prefixes, v)
			continue
		}
		if uploadSum != nil {
			if sum := uploadSum(v.path, v.time); sum != "" {
				bySum[sum] = append(bySum[sum], v.off)
				continue
			}
		}
		leftViews = append(leftViews, v)
	}
	keep := len(bySum) > 0 || len(prefixes) > 0 || len(inline) > 0
	images, err := s.pictures(r, keep)
	if err != nil {
		return err
	}
	for _, v := range s.views {
		delete(c.shots, v.off)
	}
	matched := make(map[int]bool)
	bind := func(off int64, i int) {
		matched[i] = true
		img := images[i]
		c.shots[off] = codexShot{at: s.at, n: s.n, index: i, info: api.Image{Mime: img.Mime, W: img.W, H: img.H, Later: true}}
	}
	if len(bySum) > 0 || len(inline) > 0 {
		for i, img := range images {
			sum := imageSum(img)
			if inline[sum] > 0 {
				inline[sum]--
				matched[i] = true
			} else if offsets := bySum[sum]; len(offsets) > 0 {
				bind(offsets[0], i)
				bySum[sum] = offsets[1:]
			}
		}
	}
	for _, v := range prefixes {
		index := -1
		var seen string
		for i, img := range images {
			if !strings.HasPrefix(img.Data, v.prefix) {
				continue
			}
			if seen != "" && img.Data != seen {
				index = -1 // different pictures share this prefix
				break
			}
			seen = img.Data
			if !matched[i] && index < 0 {
				index = i
			}
		}
		if index >= 0 {
			bind(v.off, index)
		}
	}
	if !ambiguousCell && len(leftViews) > 0 && len(leftViews) == len(images)-len(matched) {
		for i := range images {
			if !matched[i] {
				bind(leftViews[0].off, i)
				leftViews = leftViews[1:]
			}
		}
	}
	if _, script := c.shots[s.at]; script {
		// Do not retain the pixels. A later image request maps the compact
		// preview number back to its original index in this output.
		out := codexShot{at: s.at, n: s.n}
		for i, img := range images {
			if !matched[i] {
				img.Data = ""
				out.extra = append(out.extra, img)
				out.indices = append(out.indices, i)
			}
		}
		c.shots[s.at] = out
	}
	return nil
}

// Read the same output positions the page lists, with their original pixels.
func (s codexShot) fullScriptBlocks(r io.ReaderAt, t int64) ([]api.Block, error) {
	images, err := s.pictures(r, true)
	if err != nil {
		return nil, err
	}
	for i, index := range s.indices {
		if index >= len(images) {
			return nil, ErrNoImage
		}
		images[i] = images[index]
	}
	return scriptBlocks(s.at, t, images[:len(s.indices)]), nil
}

func (s codexShot) pictures(r io.ReaderAt, keep bool) ([]api.Image, error) {
	line := make([]byte, s.n)
	if _, err := r.ReadAt(line, s.at); err != nil {
		return nil, err
	}
	return pictures(outputOf(line), keep), nil
}

// What a rollout line is to codexViews.
const (
	codexOther  = iota
	codexView   // an ImageView or a shortened MCP picture
	codexCall   // a tool call the model made (a script's, or another's)
	codexOutput // a call's output, as the model was given it
	codexEnd    // a turn began or ended: no call of the one before is open
	codexLost   // a long line not told by its head
)

// codexStepLine is a rollout line as codexViews reads it.
type codexStepLine struct {
	kind   int
	call   string        // a call's, output's, or ImageView's id
	view   bool          // codexCall for direct view_image tool
	exec   bool          // a script call
	inline *codexWrapped // a complete MCP result
	prefix string
	// cell: the script cell a wait call takes up; yielded: the cell an output says goes on.
	cell, yielded string
	path          string
	time          int64
}

// payloadType is how a rollout line begins its payload: its type is read off the line's start,
// a line of no other kind passed over without reading it whole (a script's output may be tens of
// MB of pictures).
var payloadType = regexp.MustCompile(`"payload":\{"type":"([a-z_]+)"`)

// codexKinds are the payload types codexViews reads.
var codexKinds = map[string]bool{"item_completed": true, "task_started": true, "task_complete": true, "turn_aborted": true,
	"custom_tool_call": true, "function_call": true, "custom_tool_call_output": true, "function_call_output": true}

// codexStep is what line is to codexViews; whole false: line is only a long line's head (a
// script's output with its pictures, a long script), read off its start.
func codexStep(line []byte, whole bool) codexStepLine {
	m := payloadType.FindSubmatch(line[:min(len(line), 1024)])
	if m != nil && !codexKinds[string(m[1])] {
		return codexStepLine{}
	}
	if !whole {
		return codexHead(line, m)
	}
	var l struct {
		Timestamp string `json:"timestamp"`
		Type      string `json:"type"`
		Payload   struct {
			Type      string `json:"type"`
			Name      string `json:"name"`
			CallID    string `json:"call_id"`
			Arguments string `json:"arguments"`
			Input     string `json:"input"`
			Item      struct {
				Type, ID, Path string
				Result         *codexResult
			} `json:"item"`
			Output outputHead `json:"output"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &l) != nil {
		return codexStepLine{}
	}
	p := l.Payload
	switch {
	case l.Type == "event_msg" && p.Type == "item_completed" && p.Item.Type == "McpToolCall":
		result := p.Item.Result.read(true)
		if result.prefix != "" {
			return codexStepLine{kind: codexView, call: p.Item.ID, prefix: result.prefix}
		}
		if len(result.images) > 0 {
			return codexStepLine{kind: codexView, call: p.Item.ID, inline: result}
		}
	case l.Type == "event_msg" && p.Type == "item_completed" && p.Item.Type == "ImageView":
		return codexStepLine{kind: codexView, call: p.Item.ID, path: codexImagePath(p.Item.Path), time: codexTime(l.Timestamp)}
	case l.Type == "event_msg" && (p.Type == "task_started" || p.Type == "task_complete" || p.Type == "turn_aborted"):
		return codexStepLine{kind: codexEnd}
	case l.Type == "response_item" && (p.Type == "custom_tool_call" || p.Type == "function_call"):
		c := codexStepLine{kind: codexCall, call: p.CallID}
		switch p.Name {
		case "exec":
			c.exec = true
		case "wait":
			var a struct {
				Cell json.RawMessage `json:"cell_id"`
			}
			_ = json.Unmarshal([]byte(p.Arguments), &a)
			c.cell = strings.Trim(string(a.Cell), `"`)
		case "view_image":
			c.view = true
			var a struct {
				Path string `json:"path"`
			}
			rawArgs := p.Arguments
			if rawArgs == "" {
				rawArgs = p.Input
			}
			_ = json.Unmarshal([]byte(rawArgs), &a)
			c.path = codexImagePath(a.Path)
		}
		return c
	case l.Type == "response_item" && (p.Type == "custom_tool_call_output" || p.Type == "function_call_output"):
		return codexStepLine{kind: codexOutput, call: p.CallID, yielded: string(p.Output)}
	}
	return codexStepLine{}
}

// codexHead is what a long line is to codexViews, read off its head: its payload's type (m), its
// call's id, and an output's start. An ImageView or a turn's event is never long. One whose kind
// is not told, a call or an output it may be, is codexLost.
func codexHead(head []byte, m [][]byte) codexStepLine {
	if m == nil {
		if t := topType.FindSubmatch(head); t != nil && string(t[1]) != "response_item" && string(t[1]) != "event_msg" {
			return codexStepLine{} // compacted history, a turn's context, …
		}
		return codexStepLine{kind: codexLost}
	}
	kind := string(m[1])
	if kind != "custom_tool_call" && kind != "function_call" && kind != "custom_tool_call_output" && kind != "function_call_output" {
		return codexStepLine{}
	}
	id := callID.FindSubmatch(head[:min(len(head), 1024)])
	if id == nil {
		return codexStepLine{kind: codexLost}
	}
	if kind == "custom_tool_call" || kind == "function_call" {
		c := codexStepLine{kind: codexCall, call: string(id[1])}
		prefix := head[:min(len(head), 1024)]
		if bytes.Contains(prefix, []byte(`"name":"exec"`)) {
			c.exec = true
		} else if bytes.Contains(prefix, []byte(`"name":"wait"`)) {
			if a := waitCell.FindSubmatch(head); a != nil {
				c.cell = string(a[1])
			}
		} else if bytes.Contains(prefix, []byte(`"name":"view_image"`)) {
			c.view = true
			if a := viewPath.FindSubmatch(head); a != nil {
				var p string
				if json.Unmarshal([]byte(`"`+string(a[1])+`"`), &p) == nil {
					c.path = codexImagePath(p)
				} else {
					c.path = codexImagePath(string(a[1]))
				}
			}
		}
		return c
	}
	c := codexStepLine{kind: codexOutput, call: string(id[1])}
	if i := bytes.Index(head, []byte(`"output":`)); i >= 0 {
		var o outputHead
		_ = o.UnmarshalJSON(head[i+len(`"output":`):])
		c.yielded = string(o)
	}
	return c
}

// topType is a rollout line's own type, as Codex writes it first.
var topType = regexp.MustCompile(`^\{"timestamp":"[^"]*",(?:"ordinal":\d+,)?"type":"([a-z_]+)"`)

// callID is a call's id on a rollout line; waitCell the cell a wait call takes up, in its
// arguments (a string of JSON).
var (
	callID   = regexp.MustCompile(`"call_id":"([^"\\]+)"`)
	waitCell = regexp.MustCompile(`\\"cell_id\\":(?:\\")?([^"\\,}\s]+)`)
	viewPath = regexp.MustCompile(`\\"path\\":\\"((?:[^"\\]|\\.)*)\\"`)
)

// outputHead is, of an output, the cell a script that goes on after it names ("Script running
// with cell ID n", its text's start); "" for any other. The output is not copied.
type outputHead string

// yieldedOutput is the start of the output of a script that goes on after it, as JSON writes it.
var yieldedOutput = regexp.MustCompile(`^(?:\[\{[^{}]*?"text":)?"Script running with cell ID ([^\s\\"]+)`)

func (o *outputHead) UnmarshalJSON(b []byte) error {
	*o = ""
	if m := yieldedOutput.FindSubmatch(b[:min(len(b), 256)]); m != nil {
		*o = outputHead(m[1])
	}
	return nil
}

// outputOf is the output on a rollout line, whole.
func outputOf(line []byte) json.RawMessage {
	var l struct {
		Payload struct {
			Output json.RawMessage `json:"output"`
		} `json:"payload"`
	}
	_ = json.Unmarshal(line, &l)
	return l.Payload.Output
}

// headLine is the most of a line codexViews reads: a longer one is told by its head.
const headLine = 64 << 10

// lineHead is br's next line, without its newline, up to headLine bytes of it, and its whole
// length.
func lineHead(br *bufio.Reader) ([]byte, int, error) {
	var head []byte
	n := 0
	for {
		chunk, err := br.ReadSlice('\n')
		if err != nil && err != bufio.ErrBufferFull {
			return nil, 0, err
		}
		n += len(chunk)
		if err == nil {
			chunk = chunk[:len(chunk)-1]
		}
		if room := headLine - len(head); room > 0 {
			head = append(head, chunk[:min(len(chunk), room)]...)
		}
		if err == nil {
			return head, n - 1, nil
		}
	}
}
