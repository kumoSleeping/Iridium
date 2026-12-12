// Package prompts is the text layer of what Iridium tells an agent (docs/inputs.md): every fixed
// word of Iridium's that reaches an agent's context is in templates/, one file for each kind of
// text, and nothing else. Which parts go when is the middle layer's (internal/relay with its
// ledger), putting them together the assembly layer's (internal/ctx/assemble), handing them over
// the drivers'.
//
// The system prompt is five templates, one for each of its sections (self, glossary, rules, ir,
// profile: <role>); Iridium's words one (iridium); a channel's words one (channel).
// A template defines its pieces as named blocks ({{define "name"}}), rendered one at a time, so
// that each section's size is known.
//
// changes.json says why a section of the system prompt changed, one formal English line for each
// change (docs/inputs.md "账"): a running agent whose system prompt is older is told the lines
// for its sections since (<iridium><changed>).
package prompts

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"text/template"
)

//go:embed templates/*.tmpl changes.json
var files embed.FS

var funcs = template.FuncMap{
	"attr": Attr,
	"body": Body,
	"join": strings.Join,
}

var tmpl = template.Must(template.New("").Funcs(funcs).ParseFS(files, "templates/*.tmpl"))

// Render is the block name of the templates with data, its ends trimmed of blank lines.
func Render(name string, data any) (string, error) {
	var b bytes.Buffer
	if err := tmpl.ExecuteTemplate(&b, name, data); err != nil {
		return "", fmt.Errorf("prompts: %s: %w", name, err)
	}
	return strings.Trim(b.String(), "\n"), nil
}

// Must is Render for a block whose data cannot fail it: a broken template is a broken build,
// which the tests catch.
func Must(name string, data any) string {
	s, err := Render(name, data)
	if err != nil {
		panic(err)
	}
	return s
}

// Blocks are the names of the templates' blocks, for the tests.
func Blocks() []string {
	var out []string
	for _, t := range tmpl.Templates() {
		if n := t.Name(); n != "" && !strings.HasSuffix(n, ".tmpl") {
			out = append(out, n)
		}
	}
	return out
}

// Attr is s as an attribute's value: &, < and " escaped, on one line.
func Attr(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", `"`, "&quot;", "\n", " ").Replace(s)
}

// Body is s as an element's words: & and < escaped (Satori).
func Body(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;").Replace(s)
}

// Unbody is the words Body made, as they were.
func Unbody(s string) string {
	return strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&amp;", "&").Replace(s)
}

// Change is a change of the system prompt: its number (in order, from 1), the Iridium it came
// with, the section it changed ("self", "glossary", "rules", "ir", "role") and why, one
// formal English line.
type Change struct {
	ID      int    `json:"id"`
	Version string `json:"version"`
	Section string `json:"section"`
	Reason  string `json:"reason"`
}

var changes = func() []Change {
	b, err := files.ReadFile("changes.json")
	if err != nil {
		panic(err)
	}
	var cs []Change
	if err := json.Unmarshal(b, &cs); err != nil {
		panic(fmt.Errorf("prompts: changes.json: %w", err))
	}
	return cs
}()

// Changes are the system prompt's changes, in order.
func Changes() []Change { return append([]Change(nil), changes...) }

// Latest is the number of the last change: what a system prompt made now has.
func Latest() int {
	if len(changes) == 0 {
		return 0
	}
	return changes[len(changes)-1].ID
}

// Since are the changes after number n, of the sections has says the session has (nil: all).
func Since(n int, has func(section string) bool) []Change {
	var out []Change
	for _, c := range changes {
		if c.ID > n && (has == nil || has(c.Section)) {
			out = append(out, c)
		}
	}
	return out
}

// Hash names a text: the first 12 hex digits of its SHA-256.
func Hash(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:6])
}
