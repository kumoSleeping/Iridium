package satori

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/passthrough"
)

// IsCodeTool reports whether name is the internal ir_code Code Mode tool
// (bare or host-prefixed).
func IsCodeTool(name string) bool {
	switch strings.ToLower(name) {
	case passthrough.ToolCode, "mcp__ir__ir_code", "mcp_ir_ir_code":
		return true
	default:
		return false
	}
}

// ExpandCodeBlocks projects internal ir_code tool calls into standard native
// tool blocks (read, edit, write, bash, icu) so Code Mode stays internal to
// the model and users see the existing tool UI. When session has recorded
// runtime traces (passthrough.LoadTraces), exact resolved operations and diffs
// are used; otherwise historical/remote ir_code blocks fall back to static
// extraction from their full script.
func ExpandCodeBlocks(session string, page api.MessagePage) api.MessagePage {
	hasCode := false
	for _, b := range page.Blocks {
		if b.Kind == api.BlockKindTool && IsCodeTool(b.Name) {
			hasCode = true
			break
		}
	}
	if !hasCode {
		return page
	}

	// Pair detached result blocks onto their ir_code calls so expanded children
	// inherit outputs/images and raw ir_code results do not leak into the list.
	resultsByID := map[string]api.Block{}
	for _, b := range page.Blocks {
		if b.Kind == api.BlockKindResult && b.ID != "" {
			resultsByID[b.ID] = b
		}
	}
	droppedResults := map[string]bool{}
	var traces []passthrough.CodeTrace
	var usedTraces []bool
	if session != "" {
		traces = passthrough.LoadTraces(session)
		usedTraces = make([]bool, len(traces))
	}

	out := make([]api.Block, 0, len(page.Blocks))
	for _, b := range page.Blocks {
		if b.Kind == api.BlockKindResult && b.ID != "" && droppedResults[b.ID] {
			continue
		}
		if b.Kind != api.BlockKindTool || !IsCodeTool(b.Name) {
			out = append(out, b)
			continue
		}
		res := b.Result
		if res == nil && b.ID != "" {
			if rb, ok := resultsByID[b.ID]; ok {
				res = &api.Result{At: rb.At, Time: rb.Time, Text: rb.Text, Length: rb.Length, Error: rb.Error, Images: rb.Images}
				droppedResults[b.ID] = true
			}
		}
		code := extractCodeInput(b.Input)
		var expanded []api.Block
		if tr, ok := matchTrace(traces, usedTraces, code, b.Time); ok {
			expanded = blocksFromTrace(b, res, tr)
		} else {
			expanded = blocksFromStatic(b, res, code)
		}
		out = append(out, expanded...)
	}
	page.Blocks = out
	return page
}

func extractCodeInput(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var obj struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal([]byte(raw), &obj); err == nil && obj.Code != "" {
		return normalizeCode(obj.Code)
	}
	// Clipped JSON input: read the "code" string as far as it goes.
	if i := strings.Index(raw, `"code"`); i >= 0 {
		rest := raw[i+6:]
		if colon := strings.IndexByte(rest, ':'); colon >= 0 {
			rest = strings.TrimSpace(rest[colon+1:])
			if len(rest) > 0 && rest[0] == '"' {
				s, _ := readJSQuoted(rest, 0, '"')
				return normalizeCode(s)
			}
		}
	}
	return ""
}

func normalizeCode(code string) string {
	code = strings.TrimSpace(code)
	head, body, ok := strings.Cut(code, "\n")
	if ok && strings.HasSuffix(code, "```") {
		switch strings.TrimSpace(head) {
		case "```", "```js", "```javascript":
			code = strings.TrimSpace(strings.TrimSuffix(body, "```"))
		}
	}
	head, body, ok = strings.Cut(code, "\n")
	if ok && strings.HasPrefix(head, "// @options:") {
		code = strings.TrimSpace(body)
	}
	return code
}

func matchTrace(traces []passthrough.CodeTrace, used []bool, code string, blockTime int64) (passthrough.CodeTrace, bool) {
	if len(traces) == 0 || code == "" {
		return passthrough.CodeTrace{}, false
	}
	hash := passthrough.CodeHash(code)
	best := -1
	bestDiff := int64(math.MaxInt64)
	for i, tr := range traces {
		if used[i] || tr.Hash != hash {
			continue
		}
		if blockTime > 0 && tr.Started > 0 {
			d := tr.Started - blockTime
			if d < 0 {
				d = -d
			}
			if d < bestDiff {
				bestDiff = d
				best = i
			}
		} else if best < 0 {
			best = i
		}
	}
	if best < 0 {
		return passthrough.CodeTrace{}, false
	}
	used[best] = true
	return traces[best], true
}

func blocksFromTrace(orig api.Block, res *api.Result, tr passthrough.CodeTrace) []api.Block {
	var blocks []api.Block
	hasErrStep := false
	for i, st := range tr.Steps {
		if st.Error {
			hasErrStep = true
		}
		t0 := st.Started
		if t0 == 0 {
			t0 = orig.Time
		}
		t1 := st.Ended
		if t1 == 0 && res != nil {
			t1 = res.Time
		}
		blocks = append(blocks, api.Block{
			At:    fmt.Sprintf("%s.%d", orig.At, i),
			Kind:  api.BlockKindTool,
			ID:    fmt.Sprintf("%s:%d", orig.ID, i),
			Name:  st.Name,
			Input: st.Input,
			Time:  t0,
			Result: &api.Result{
				At:    fmt.Sprintf("%s.%d.r", orig.At, i),
				Time:  t1,
				Text:  st.Output,
				Error: st.Error,
			},
		})
	}
	// Preserve transcript images (their bytes live at orig's result.At).
	if res != nil && len(res.Images) > 0 {
		target := -1
		for i := len(tr.Steps) - 1; i >= 0; i-- {
			if tr.Steps[i].HasImage {
				target = i
				break
			}
		}
		if target < 0 && len(blocks) > 0 {
			target = len(blocks) - 1
		}
		if target >= 0 {
			blocks[target].Result.At = res.At
			blocks[target].Result.Images = res.Images
		} else {
			blocks = append(blocks, api.Block{
				At:    orig.At + ".0",
				Kind:  api.BlockKindTool,
				ID:    orig.ID + ":0",
				Name:  "read",
				Input: `{}`,
				Time:  orig.Time,
				Result: &api.Result{
					At:     res.At,
					Time:   res.Time,
					Text:   res.Text,
					Error:  res.Error,
					Images: res.Images,
				},
			})
		}
	}
	if tr.RunError != "" && !hasErrStep {
		idx := len(blocks)
		blocks = append(blocks, api.Block{
			At:    fmt.Sprintf("%s.%d", orig.At, idx),
			Kind:  api.BlockKindTool,
			ID:    fmt.Sprintf("%s:%d", orig.ID, idx),
			Name:  "bash",
			Input: `{}`,
			Time:  tr.Ended,
			Result: &api.Result{
				At:    fmt.Sprintf("%s.%d.r", orig.At, idx),
				Time:  tr.Ended,
				Text:  tr.RunError,
				Error: true,
			},
		})
	} else if len(blocks) == 0 && res != nil && res.Error {
		blocks = append(blocks, api.Block{
			At:    orig.At + ".0",
			Kind:  api.BlockKindTool,
			ID:    orig.ID + ":0",
			Name:  "bash",
			Input: `{}`,
			Time:  orig.Time,
			Result: &api.Result{
				At:    res.At,
				Time:  res.Time,
				Text:  res.Text,
				Error: true,
			},
		})
	}
	return blocks
}

// --- static fallback extractor (for historical untraced ir_code blocks) ---

type jsTok struct {
	kind string // "id", "str", "tpl", "num", "punc"
	val  string
	cut  bool
	tpl  []jsTplPart
}

type jsTplPart struct {
	isExpr bool
	str    string
	expr   []jsTok
}

type jsStr struct {
	val   string
	exact bool
}

type jsOp struct {
	kind    string // "read", "edit", "write", "bash", "sh", "api", "cu"
	path    string
	old     string
	next    string
	content string
	exact   bool
	offset  int
	limit   int
	place   string
	command string
	with    string
	method  string
	apiPath string
	apiBody string
	comp    string
	script  string
}

type jsAlias struct {
	irMethod string // non-empty for direct ir.<method> wrapper
	params   []string
	argExprs [][]jsTok
	body     []jsTok
	vars     map[string]jsStr
	aliases  map[string]jsAlias
}

func readJSQuoted(src string, start int, q byte) (string, int) {
	var b strings.Builder
	i := start + 1
	for i < len(src) {
		c := src[i]
		if c == q {
			return b.String(), i + 1
		}
		if c == '\\' {
			if i+1 >= len(src) {
				return b.String(), len(src)
			}
			i++
			switch src[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '0':
				b.WriteByte(0)
			case '\n':
			case 'u':
				if i+4 < len(src) {
					if v, err := strconv.ParseInt(src[i+1:i+5], 16, 32); err == nil {
						b.WriteRune(rune(v))
						i += 4
					}
				}
			case 'x':
				if i+2 < len(src) {
					if v, err := strconv.ParseInt(src[i+1:i+3], 16, 32); err == nil {
						b.WriteRune(rune(v))
						i += 2
					}
				}
			default:
				b.WriteByte(src[i])
			}
			i++
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String(), len(src)
}

func readJSTemplate(src string, start int) ([]jsTplPart, int, bool) {
	var parts []jsTplPart
	var buf strings.Builder
	i := start + 1
	for i < len(src) {
		c := src[i]
		if c == '`' {
			if buf.Len() > 0 {
				parts = append(parts, jsTplPart{str: buf.String()})
			}
			return parts, i + 1, false
		}
		if c == '\\' && i+1 < len(src) {
			i++
			switch src[i] {
			case 'n':
				buf.WriteByte('\n')
			case 'r':
				buf.WriteByte('\r')
			case 't':
				buf.WriteByte('\t')
			default:
				buf.WriteByte(src[i])
			}
			i++
			continue
		}
		if c == '$' && i+1 < len(src) && src[i+1] == '{' {
			if buf.Len() > 0 {
				parts = append(parts, jsTplPart{str: buf.String()})
				buf.Reset()
			}
			i += 2
			exprStart := i
			depth := 1
			for i < len(src) && depth > 0 {
				switch src[i] {
				case '\'', '"':
					_, i = readJSQuoted(src, i, src[i])
				case '`':
					_, i, _ = readJSTemplate(src, i)
				case '{':
					depth++
					i++
				case '}':
					depth--
					i++
				default:
					i++
				}
			}
			exprEnd := i
			if depth == 0 {
				exprEnd = i - 1
			}
			parts = append(parts, jsTplPart{isExpr: true, expr: tokenizeJS(src[exprStart:exprEnd])})
			continue
		}
		buf.WriteByte(c)
		i++
	}
	if buf.Len() > 0 {
		parts = append(parts, jsTplPart{str: buf.String()})
	}
	return parts, len(src), true
}

func skipJSRegex(src string, start int) int {
	i := start + 1
	inClass := false
	for i < len(src) {
		c := src[i]
		if c == '\\' {
			i += 2
			continue
		}
		if c == '[' {
			inClass = true
		} else if c == ']' {
			inClass = false
		} else if c == '/' && !inClass {
			i++
			for i < len(src) && ((src[i] >= 'a' && src[i] <= 'z') || (src[i] >= 'A' && src[i] <= 'Z')) {
				i++
			}
			return i
		} else if c == '\n' {
			return start + 1
		}
		i++
	}
	return len(src)
}

func tokenizeJS(src string) []jsTok {
	var out []jsTok
	i := 0
	for i < len(src) {
		c := src[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			i++
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '/' {
			if nl := strings.IndexByte(src[i+2:], '\n'); nl >= 0 {
				i += 2 + nl + 1
			} else {
				i = len(src)
			}
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			if end := strings.Index(src[i+2:], "*/"); end >= 0 {
				i += 2 + end + 2
			} else {
				i = len(src)
			}
			continue
		}
		if c == '/' {
			allowsRegex := len(out) == 0
			if !allowsRegex {
				prev := out[len(out)-1]
				if prev.kind == "punc" && strings.Contains("([{,;=:+?!&|", prev.val) || prev.val == "=>" {
					allowsRegex = true
				} else if prev.kind == "id" {
					switch prev.val {
					case "return", "typeof", "void", "delete", "in", "of", "case", "throw", "new":
						allowsRegex = true
					}
				}
			}
			if allowsRegex {
				if next := skipJSRegex(src, i); next > i+1 {
					out = append(out, jsTok{kind: "punc", val: "/re/"})
					i = next
					continue
				}
			}
		}
		if c == '\'' || c == '"' {
			v, next := readJSQuoted(src, i, c)
			cut := next == len(src) && (len(src) == i+1 || src[len(src)-1] != c)
			out = append(out, jsTok{kind: "str", val: v, cut: cut})
			i = next
			continue
		}
		if c == '`' {
			parts, next, cut := readJSTemplate(src, i)
			out = append(out, jsTok{kind: "tpl", tpl: parts, cut: cut})
			i = next
			continue
		}
		if c == '=' && i+1 < len(src) && src[i+1] == '>' {
			out = append(out, jsTok{kind: "punc", val: "=>"})
			i += 2
			continue
		}
		if (c == '=' || c == '!') && i+1 < len(src) && src[i+1] == '=' {
			n := 2
			if i+2 < len(src) && src[i+2] == '=' {
				n = 3
			}
			out = append(out, jsTok{kind: "punc", val: src[i : i+n]})
			i += n
			continue
		}
		if (c == '&' || c == '|') && i+1 < len(src) && src[i+1] == c {
			out = append(out, jsTok{kind: "punc", val: src[i : i+2]})
			i += 2
			continue
		}
		if strings.ContainsRune("(){}[],;.=+:?!&|", rune(c)) {
			out = append(out, jsTok{kind: "punc", val: string(c)})
			i++
			continue
		}
		if c >= '0' && c <= '9' {
			j := i + 1
			for j < len(src) && ((src[j] >= '0' && src[j] <= '9') || src[j] == '.' || src[j] == '_') {
				j++
			}
			out = append(out, jsTok{kind: "num", val: src[i:j]})
			i = j
			continue
		}
		if c == '_' || c == '$' || unicode.IsLetter(rune(c)) {
			j := i + 1
			for j < len(src) && (src[j] == '_' || src[j] == '$' || unicode.IsLetter(rune(src[j])) || unicode.IsDigit(rune(src[j]))) {
				j++
			}
			out = append(out, jsTok{kind: "id", val: src[i:j]})
			i = j
			continue
		}
		i++
	}
	return out
}

func jsMatchClose(toks []jsTok, openIdx int, open, close string) int {
	depth := 0
	for i := openIdx; i < len(toks); i++ {
		if toks[i].kind == "punc" {
			if toks[i].val == open {
				depth++
			} else if toks[i].val == close {
				depth--
				if depth == 0 {
					return i
				}
			}
		}
	}
	return len(toks)
}

func jsSplitArgs(toks []jsTok, start, end int) [][]jsTok {
	var args [][]jsTok
	var cur []jsTok
	p, b, k := 0, 0, 0
	for i := start; i < end; i++ {
		t := toks[i]
		if t.kind == "punc" {
			switch t.val {
			case "(":
				p++
			case ")":
				if p > 0 {
					p--
				}
			case "{":
				b++
			case "}":
				if b > 0 {
					b--
				}
			case "[":
				k++
			case "]":
				if k > 0 {
					k--
				}
			case ",":
				if p == 0 && b == 0 && k == 0 {
					args = append(args, cur)
					cur = nil
					continue
				}
			}
		}
		cur = append(cur, t)
	}
	if len(cur) > 0 {
		args = append(args, cur)
	}
	return args
}

func jsEvalStr(toks []jsTok, vars map[string]jsStr) (jsStr, bool) {
	if len(toks) == 0 {
		return jsStr{}, false
	}
	if toks[0].kind == "punc" && toks[0].val == "[" {
		closeIdx := jsMatchClose(toks, 0, "[", "]")
		items := jsSplitArgs(toks, 1, closeIdx)
		var parts []string
		exact := closeIdx < len(toks)
		for _, it := range items {
			v, ok := jsEvalStr(it, vars)
			if !ok {
				return jsStr{}, false
			}
			parts = append(parts, v.val)
			if !v.exact {
				exact = false
			}
		}
		if len(parts) == 0 {
			return jsStr{}, false
		}
		return jsStr{val: strings.Join(parts, " "), exact: exact}, true
	}
	var pieces [][]jsTok
	var cur []jsTok
	depth := 0
	for _, t := range toks {
		if t.kind == "punc" {
			switch t.val {
			case "(", "{", "[":
				depth++
			case ")", "}", "]":
				if depth > 0 {
					depth--
				}
			case "+":
				if depth == 0 {
					pieces = append(pieces, cur)
					cur = nil
					continue
				}
			}
		}
		cur = append(cur, t)
	}
	if len(cur) > 0 {
		pieces = append(pieces, cur)
	}
	var b strings.Builder
	exact := true
	anyKnown := false
	leadingUnknown := false
	for idx, piece := range pieces {
		if len(piece) == 0 {
			continue
		}
		first := piece[0]
		switch {
		case len(piece) == 1 && first.kind == "str":
			v := first.val
			// Drop leading "/" after an unknown dynamic base (e.g. load("dev") + "/internal/cu/engine.go").
			if leadingUnknown && b.Len() == 0 {
				v = strings.TrimPrefix(v, "/")
			}
			b.WriteString(v)
			anyKnown = true
			if first.cut {
				exact = false
			}
		case len(piece) == 1 && first.kind == "tpl":
			anyKnown = true
			if first.cut {
				exact = false
			}
			for _, part := range first.tpl {
				if !part.isExpr {
					s := part.str
					if leadingUnknown && b.Len() == 0 {
						s = strings.TrimPrefix(s, "/")
					}
					b.WriteString(s)
				} else if ev, ok := jsEvalStr(part.expr, vars); ok {
					b.WriteString(ev.val)
					if !ev.exact {
						exact = false
					}
				} else {
					exact = false
					if b.Len() == 0 {
						leadingUnknown = true
					}
				}
			}
		case len(piece) == 1 && first.kind == "id":
			if bound, ok := vars[first.val]; ok {
				v := bound.val
				if leadingUnknown && b.Len() == 0 {
					v = strings.TrimPrefix(v, "/")
				}
				b.WriteString(v)
				anyKnown = true
				if !bound.exact {
					exact = false
				}
			} else {
				exact = false
				if idx == 0 && b.Len() == 0 {
					leadingUnknown = true
				}
			}
		default:
			exact = false
			if idx == 0 && b.Len() == 0 {
				leadingUnknown = true
			}
		}
	}
	if !anyKnown || b.Len() == 0 {
		return jsStr{}, false
	}
	return jsStr{val: b.String(), exact: exact}, true
}

func jsEvalObj(toks []jsTok, vars map[string]jsStr) map[string]any {
	if len(toks) == 0 || toks[0].kind != "punc" || toks[0].val != "{" {
		return nil
	}
	closeIdx := jsMatchClose(toks, 0, "{", "}")
	entries := jsSplitArgs(toks, 1, closeIdx)
	out := map[string]any{}
	for _, entry := range entries {
		if len(entry) == 0 {
			continue
		}
		if entry[0].kind != "id" && entry[0].kind != "str" {
			continue
		}
		k := entry[0].val
		if len(entry) == 1 && entry[0].kind == "id" {
			if v, ok := vars[k]; ok {
				out[k] = v.val
			}
			continue
		}
		if len(entry) < 3 || entry[1].kind != "punc" || entry[1].val != ":" {
			continue
		}
		vt := entry[2:]
		if len(vt) == 1 && vt[0].kind == "num" {
			if n, err := strconv.Atoi(vt[0].val); err == nil {
				out[k] = n
			}
		} else if sv, ok := jsEvalStr(vt, vars); ok {
			out[k] = sv.val
		}
	}
	return out
}

func jsCompactRaw(toks []jsTok) string {
	var parts []string
	for _, t := range toks {
		switch t.kind {
		case "str":
			b, _ := json.Marshal(t.val)
			parts = append(parts, string(b))
		case "tpl":
			parts = append(parts, "`…`")
		default:
			parts = append(parts, t.val)
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func jsArrowHeader(toks []jsTok, idx int) ([]string, int, bool) {
	if idx+1 < len(toks) && toks[idx].kind == "id" && toks[idx+1].kind == "punc" && toks[idx+1].val == "=>" {
		return []string{toks[idx].val}, idx + 2, true
	}
	if idx < len(toks) && toks[idx].kind == "punc" && toks[idx].val == "(" {
		closeIdx := jsMatchClose(toks, idx, "(", ")")
		if closeIdx+1 < len(toks) && toks[closeIdx+1].kind == "punc" && toks[closeIdx+1].val == "=>" {
			var params []string
			for _, a := range jsSplitArgs(toks, idx+1, closeIdx) {
				if len(a) > 0 && a[0].kind == "id" {
					params = append(params, a[0].val)
				}
			}
			return params, closeIdx + 2, true
		}
	}
	return nil, 0, false
}

func jsExprEnd(toks []jsTok, start int) int {
	p, b, k := 0, 0, 0
	for i := start; i < len(toks); i++ {
		if toks[i].kind != "punc" {
			continue
		}
		switch toks[i].val {
		case "(":
			p++
		case ")":
			if p == 0 {
				return i
			}
			p--
		case "{":
			b++
		case "}":
			if b == 0 {
				return i
			}
			b--
		case "[":
			k++
		case "]":
			if k == 0 {
				return i
			}
			k--
		case ",", ";":
			if p == 0 && b == 0 && k == 0 {
				return i
			}
		}
	}
	return len(toks)
}

func cloneVars(m map[string]jsStr) map[string]jsStr {
	out := make(map[string]jsStr, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneAliases(m map[string]jsAlias) map[string]jsAlias {
	out := make(map[string]jsAlias, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func isIRMethod(s string) bool {
	switch s {
	case "read", "edit", "write", "sh", "bash", "api", "cu":
		return true
	default:
		return false
	}
}

func makeJSAlias(params []string, body []jsTok, vars map[string]jsStr, aliases map[string]jsAlias) jsAlias {
	expr := body
	if len(expr) > 0 && expr[0].kind == "punc" && expr[0].val == "{" {
		closeIdx := jsMatchClose(expr, 0, "{", "}")
		expr = expr[1:closeIdx]
		if len(expr) > 0 && expr[0].kind == "id" && expr[0].val == "return" {
			expr = expr[1:]
		}
		for len(expr) > 0 && expr[len(expr)-1].kind == "punc" && expr[len(expr)-1].val == ";" {
			expr = expr[:len(expr)-1]
		}
	}
	if len(expr) >= 4 && expr[0].kind == "id" && expr[0].val == "ir" &&
		expr[1].kind == "punc" && expr[1].val == "." &&
		expr[2].kind == "id" && isIRMethod(expr[2].val) &&
		expr[3].kind == "punc" && expr[3].val == "(" {
		closeIdx := jsMatchClose(expr, 3, "(", ")")
		if closeIdx == len(expr)-1 {
			return jsAlias{
				irMethod: expr[2].val,
				params:   params,
				argExprs: jsSplitArgs(expr, 4, closeIdx),
				vars:     cloneVars(vars),
			}
		}
	}
	return jsAlias{
		params:  params,
		body:    body,
		vars:    cloneVars(vars),
		aliases: cloneAliases(aliases),
	}
}

func recordStaticIR(method string, args [][]jsTok, vars map[string]jsStr, ops *[]jsOp) {
	switch method {
	case "read":
		p, _ := jsEvalStr(argAt(args, 0), vars)
		o := jsEvalObj(argAt(args, 1), vars)
		op := jsOp{kind: "read", path: p.val}
		if v, ok := o["offset"].(int); ok {
			op.offset = v
		}
		if v, ok := o["limit"].(int); ok {
			op.limit = v
		}
		if op.path != "" {
			*ops = append(*ops, op)
		}
	case "edit":
		p, _ := jsEvalStr(argAt(args, 0), vars)
		oldV, oldOK := jsEvalStr(argAt(args, 1), vars)
		nextV, nextOK := jsEvalStr(argAt(args, 2), vars)
		*ops = append(*ops, jsOp{
			kind: "edit", path: p.val,
			old: oldV.val, next: nextV.val,
			exact: oldOK && nextOK && oldV.exact && nextV.exact,
		})
	case "write":
		p, _ := jsEvalStr(argAt(args, 0), vars)
		c, cOK := jsEvalStr(argAt(args, 1), vars)
		*ops = append(*ops, jsOp{
			kind: "write", path: p.val,
			content: c.val, exact: cOK && c.exact,
		})
	case "bash":
		c, _ := jsEvalStr(argAt(args, 0), vars)
		if cmd := strings.TrimSpace(c.val); cmd != "" {
			*ops = append(*ops, jsOp{kind: "bash", command: cmd})
		}
	case "sh":
		pl, _ := jsEvalStr(argAt(args, 0), vars)
		c, _ := jsEvalStr(argAt(args, 1), vars)
		o := jsEvalObj(argAt(args, 2), vars)
		cmd := strings.TrimSpace(c.val)
		if cmd != "" {
			op := jsOp{kind: "sh", place: pl.val, command: cmd}
			if w, ok := o["with"].(string); ok {
				op.with = w
			}
			*ops = append(*ops, op)
		}
	case "api":
		m, _ := jsEvalStr(argAt(args, 0), vars)
		p, _ := jsEvalStr(argAt(args, 1), vars)
		if p.val != "" {
			body := ""
			if len(args) > 2 && len(args[2]) > 0 {
				body = jsCompactRaw(args[2])
			}
			*ops = append(*ops, jsOp{kind: "api", method: strings.ToUpper(m.val), apiPath: p.val, apiBody: body})
		}
	case "cu":
		comp, _ := jsEvalStr(argAt(args, 0), vars)
		script, _ := jsEvalStr(argAt(args, 1), vars)
		op := jsOp{kind: "cu", comp: comp.val, script: script.val}
		*ops = append(*ops, op)
	}
}

func argAt(args [][]jsTok, idx int) []jsTok {
	if idx < len(args) {
		return args[idx]
	}
	return nil
}

func scanJSTokens(toks []jsTok, vars map[string]jsStr, aliases map[string]jsAlias, depth int) []jsOp {
	var ops []jsOp
	i := 0
	for i < len(toks) {
		t := toks[i]
		// function name(p1, p2) { ... }
		if t.kind == "id" && t.val == "function" && i+2 < len(toks) && toks[i+1].kind == "id" && toks[i+2].kind == "punc" && toks[i+2].val == "(" {
			fnName := toks[i+1].val
			closeP := jsMatchClose(toks, i+2, "(", ")")
			var params []string
			for _, a := range jsSplitArgs(toks, i+3, closeP) {
				if len(a) > 0 && a[0].kind == "id" {
					params = append(params, a[0].val)
				}
			}
			if closeP+1 < len(toks) && toks[closeP+1].kind == "punc" && toks[closeP+1].val == "{" {
				closeB := jsMatchClose(toks, closeP+1, "{", "}")
				end := closeB + 1
				if end > len(toks) {
					end = len(toks)
				}
				aliases[fnName] = makeJSAlias(params, toks[closeP+1:end], vars, aliases)
				i = end
				continue
			}
		}
		// const/let/var bindings
		if t.kind == "id" && (t.val == "const" || t.val == "let" || t.val == "var") {
			j := i + 1
			for j+2 <= len(toks) {
				if toks[j].kind != "id" || toks[j+1].kind != "punc" || toks[j+1].val != "=" {
					break
				}
				varName := toks[j].val
				rhsStart := j + 2
				if params, bodyStart, ok := jsArrowHeader(toks, rhsStart); ok {
					var bodyEnd int
					if bodyStart < len(toks) && toks[bodyStart].kind == "punc" && toks[bodyStart].val == "{" {
						bodyEnd = jsMatchClose(toks, bodyStart, "{", "}") + 1
						if bodyEnd > len(toks) {
							bodyEnd = len(toks)
						}
					} else {
						bodyEnd = jsExprEnd(toks, bodyStart)
					}
					aliases[varName] = makeJSAlias(params, toks[bodyStart:bodyEnd], vars, aliases)
					j = bodyEnd
					if j < len(toks) && toks[j].kind == "punc" && toks[j].val == "," {
						j++
						continue
					}
					break
				}
				exprEnd := jsExprEnd(toks, rhsStart)
				rhs := toks[rhsStart:exprEnd]
				hasCall := false
				for idx, rt := range rhs {
					if rt.kind == "id" && idx+1 < len(rhs) && rhs[idx+1].kind == "punc" && (rhs[idx+1].val == "(" || (rt.val == "ir" && rhs[idx+1].val == ".")) {
						hasCall = true
						break
					}
				}
				if !hasCall {
					if sv, ok := jsEvalStr(rhs, vars); ok {
						vars[varName] = sv
					}
					j = exprEnd
					if j < len(toks) && toks[j].kind == "punc" && toks[j].val == "," {
						j++
						continue
					}
					break
				}
				// RHS calls a function (e.g. `const dir = load('dev') + '/'` or `let a = ir.sh(...)`):
				// let main loop scan inside it.
				j = rhsStart
				break
			}
			if j > i+1 {
				i = j
				continue
			}
		}
		// ir.<method>(...)
		if t.kind == "id" && t.val == "ir" && i+3 < len(toks) &&
			toks[i+1].kind == "punc" && toks[i+1].val == "." &&
			toks[i+2].kind == "id" && isIRMethod(toks[i+2].val) &&
			toks[i+3].kind == "punc" && toks[i+3].val == "(" {
			closeIdx := jsMatchClose(toks, i+3, "(", ")")
			args := jsSplitArgs(toks, i+4, closeIdx)
			recordStaticIR(toks[i+2].val, args, vars, &ops)
			i = closeIdx + 1
			continue
		}
		// Helper alias calls (not property methods `.foo(`)
		isProp := i > 0 && toks[i-1].kind == "punc" && toks[i-1].val == "."
		if !isProp && t.kind == "id" && i+1 < len(toks) && toks[i+1].kind == "punc" && toks[i+1].val == "(" {
			if alias, ok := aliases[t.val]; ok {
				closeIdx := jsMatchClose(toks, i+1, "(", ")")
				args := jsSplitArgs(toks, i+2, closeIdx)
				if alias.irMethod != "" {
					bound := cloneVars(alias.vars)
					for p := 0; p < len(alias.params) && p < len(args); p++ {
						if sv, ok := jsEvalStr(args[p], vars); ok {
							bound[alias.params[p]] = sv
						}
					}
					recordStaticIR(alias.irMethod, alias.argExprs, bound, &ops)
				} else if depth < 4 {
					bound := cloneVars(alias.vars)
					for p := 0; p < len(alias.params) && p < len(args); p++ {
						if sv, ok := jsEvalStr(args[p], vars); ok {
							bound[alias.params[p]] = sv
						}
					}
					ops = append(ops, scanJSTokens(alias.body, bound, cloneAliases(alias.aliases), depth+1)...)
				}
				i = closeIdx + 1
				continue
			}
		}
		i++
	}
	return ops
}

// collapseStaticOps merges read(p) + write(p) on the same path into one edit(p)
// (matching Harumi's & Eito's change(f, fn) pattern) so users don't see duplicate rows.
func collapseStaticOps(ops []jsOp) []jsOp {
	out := make([]jsOp, 0, len(ops))
	readIdx := map[string]int{}
	for _, op := range ops {
		switch op.kind {
		case "read":
			readIdx[op.path] = len(out)
			out = append(out, op)
		case "write":
			if idx, ok := readIdx[op.path]; ok && op.path != "" && idx < len(out) && out[idx].kind == "read" {
				out[idx].kind = "" // drop paired read
				delete(readIdx, op.path)
				out = append(out, jsOp{kind: "edit", path: op.path})
				continue
			}
			out = append(out, op)
		default:
			out = append(out, op)
		}
	}
	clean := make([]jsOp, 0, len(out))
	for _, op := range out {
		if op.kind != "" {
			clean = append(clean, op)
		}
	}
	return clean
}

// unwrapShellJSON extracts real stdout/stderr when an ir_code script printed
// JSON.stringify(ir.sh(...)) or text(ir.sh(...)).
func unwrapShellJSON(text string) (out string, exitErr bool, unwrapped bool) {
	s := strings.TrimSpace(text)
	if !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
		return text, false, false
	}
	var m struct {
		Code   *int   `json:"code"`
		Stdout string `json:"stdout"`
		Stderr string `json:"stderr"`
	}
	if err := json.Unmarshal([]byte(s), &m); err != nil || m.Code == nil {
		return text, false, false
	}
	out = m.Stdout
	if m.Stderr != "" {
		if out != "" && !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		out += m.Stderr
	}
	return out, *m.Code != 0, true
}

func blocksFromStatic(orig api.Block, res *api.Result, code string) []api.Block {
	ops := collapseStaticOps(scanJSTokens(tokenizeJS(code), map[string]jsStr{}, map[string]jsAlias{}, 0))
	if len(ops) == 0 {
		if res == nil {
			// Still running without any recognized op yet: hide internal wrapper until done.
			return nil
		}
		if !res.Error && len(res.Images) == 0 {
			// Pure store/load/JS bookkeeping: do not show to user.
			return nil
		}
		name := "bash"
		if len(res.Images) > 0 && !res.Error {
			name = "read"
		}
		text, exitErr, _ := unwrapShellJSON(res.Text)
		return []api.Block{{
			At:    orig.At + ".0",
			Kind:  api.BlockKindTool,
			ID:    orig.ID + ":0",
			Name:  name,
			Input: `{}`,
			Time:  orig.Time,
			Result: &api.Result{
				At:     res.At,
				Time:   res.Time,
				Text:   text,
				Length: res.Length,
				Error:  res.Error || exitErr,
				Images: res.Images,
			},
		}}
	}

	blocks := make([]api.Block, 0, len(ops))
	for i, op := range ops {
		var name string
		in := map[string]any{}
		switch op.kind {
		case "read":
			name = "read"
			in["file_path"] = op.path
			if op.offset != 0 {
				in["offset"] = op.offset
			}
			if op.limit != 0 {
				in["limit"] = op.limit
			}
		case "edit":
			name = "edit"
			in["file_path"] = op.path
			if op.exact {
				in["old_string"] = op.old
				in["new_string"] = op.next
			}
		case "write":
			name = "write"
			in["file_path"] = op.path
			if op.exact {
				in["content"] = op.content
			}
		case "bash":
			name = "bash"
			in["command"] = op.command
		case "sh":
			name = "bash"
			in["command"] = op.command
			if op.place != "" {
				in["place"] = op.place
			}
			if op.with != "" {
				in["with"] = op.with
			}
		case "api":
			name = "bash"
			cmd := "ir api " + op.apiPath
			if strings.Contains(op.apiPath, "/") && op.method != "" {
				cmd = "ir api " + op.method + " " + op.apiPath
			}
			if op.apiBody != "" && len(op.apiBody) <= 200 {
				cmd += " " + op.apiBody
			}
			in["command"] = cmd
		case "cu":
			name = passthrough.ToolICU
			if op.comp != "" {
				in["computer"] = op.comp
			}
			if op.script != "" {
				in["script"] = op.script
			}
		}
		rawIn, _ := json.Marshal(in)
		var r *api.Result
		if res != nil {
			r = &api.Result{At: fmt.Sprintf("%s.%d.r", orig.At, i), Time: res.Time}
		}
		blocks = append(blocks, api.Block{
			At:     fmt.Sprintf("%s.%d", orig.At, i),
			Kind:   api.BlockKindTool,
			ID:     fmt.Sprintf("%s:%d", orig.ID, i),
			Name:   name,
			Input:  string(rawIn),
			Time:   orig.Time,
			Result: r,
		})
	}

	if res != nil {
		text, exitErr, unwrapped := unwrapShellJSON(res.Text)
		// Attach output text to the shell step if present (or last step), and images to icu/last.
		outTarget := len(blocks) - 1
		if len(blocks) > 1 {
			for i := len(blocks) - 1; i >= 0; i-- {
				if blocks[i].Name == "bash" {
					outTarget = i
					break
				}
			}
		}
		blocks[outTarget].Result.Text = text
		if !unwrapped {
			blocks[outTarget].Result.Length = res.Length
		}
		blocks[outTarget].Result.Error = res.Error || exitErr
		if len(res.Images) > 0 {
			imgTarget := len(blocks) - 1
			for i := len(blocks) - 1; i >= 0; i-- {
				if blocks[i].Name == passthrough.ToolICU || blocks[i].Name == "read" {
					imgTarget = i
					break
				}
			}
			blocks[imgTarget].Result.At = res.At
			blocks[imgTarget].Result.Images = res.Images
		}
	}
	return blocks
}
