package satori

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kumoSleeping/iridium/internal/api"
)

// A channel's message as an agent of it was given it, in that agent's own record (docs/channels.md
// "增量", "网页"): Satori's forward, a <message forward> of the messages it was given this time
// (each a <message> with its <author>, its words as the agent got them), the one that called it
// last; before it
//
//	<iridium:relay channel name seq/>
//
// which channel and the number of the message that called it, to go there. Only the standard
// forward and those plain attributes: what else Iridium gave (its <iridium> words, the members
// table, its to-dos) is the internal interface's, the session's injections (kumo, 2026-11-26:
// the standard interface and the internal one kept apart). A client that knows only Satori sees
// the forward.
const elRelay = Adapter + ":relay"

// Relay is what a channel gave an agent with one of its messages.
type Relay struct {
	Channel string
	Name    string
	Seq     int64
	Msgs    []RelayMsg
}

// RelayMsg is a message of the forward: ID its number ("3-5" for a turn told in a line), who
// said it, its words as the agent was given them.
type RelayMsg struct {
	ID   string
	User User
	Text string
	Turn bool // a turn in a line (its first words), not the words whole
}

// Relayer is a Backend that knows what its channels gave their agents.
type Relayer interface {
	// Relay is what block b of session's record is, if it is a channel's message given to it.
	Relay(session string, b api.Block) (Relay, bool)
}

// relayContent is user block b as the relay r: its mark, the relay, the forward.
func relayContent(b api.Block, r Relay, mask func(string) string) string {
	mark := b
	mark.Text = ""
	head := blockContent(mark, "", "", "", mask)
	kv := []string{"channel", r.Channel, "name", mask(r.Name), "seq", strconv.FormatInt(r.Seq, 10)}
	out := head + String([]Element{Tag(elRelay, kv)}) + "<message forward>"
	for _, m := range r.Msgs {
		kv := []string{"name", mask(m.User.Name)}
		if m.User.ID != "" {
			kv = append([]string{"id", m.User.ID}, kv...)
		}
		msg := String([]Element{Tag("author", kv), Text(mask(m.Text))})
		if m.Turn {
			msg += String([]Element{Tag(Adapter+":turn", nil)})
		}
		out += `<message id="` + Escape(m.ID) + `">` + msg + "</message>"
	}
	return out + "</message>"
}

// replaceAtElements rewrites each <at .../> or <at ...>...</at> in s using repl.
func replaceAtElements(s string, repl func(raw string, el Element) string) string {
	if !strings.Contains(s, "<at") {
		return s
	}
	var b strings.Builder
	last := 0
	for i := 0; i < len(s); {
		rel := strings.Index(s[i:], "<at")
		if rel < 0 {
			break
		}
		pos := i + rel
		el, end, ok := scanAtElement(s[pos:])
		if !ok {
			i = pos + 3
			continue
		}
		b.WriteString(s[last:pos])
		b.WriteString(repl(s[pos:pos+end], el))
		i = pos + end
		last = i
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// AtWords is text with each <at> written in it (outside code) as the words that call it: "@"
// and its name, "@全体成员" for <at type="all"/>, "@全体Agent" for <at role="agent"/>; one whose
// id name knows (an agent by its nick, a person by their name, of this Iridium or another) by
// that name now (docs/channels.md "叫起谁": Markdown and Satori's elements may be mixed in what
// is said, Iridium reads both).
func AtWords(text string, name func(id string) string) string {
	if !strings.Contains(text, "<at") {
		return text
	}
	return outsideCode(text, func(s string) string {
		return replaceAtElements(s, func(_ string, el Element) string {
			return Plain([]Element{atName(el, name)}, nil)
		})
	})
}

// MapAts is text with each <at> written in it (outside code) as f writes it.
func MapAts(text string, f func(e Element) string) string {
	if !strings.Contains(text, "<at") {
		return text
	}
	return outsideCode(text, func(s string) string {
		return replaceAtElements(s, func(_ string, el Element) string {
			return f(el)
		})
	})
}

// Session references in message content and in plain words (_data.text). A page or
// agent can also write the Satori element as text, escaped on the wire.
const sessionRefID = `((?:[\w.-]{1,64}/)?[\w-]{1,64})`

var (
	sessionLink = regexp.MustCompile(`\]\((?:<|&lt;)?ir:session/` + sessionRefID + `(?:>|&gt;)?\)`)
	// A broken sharp must not take the next element's ID, even in escaped content.
	sharpTag = regexp.MustCompile(`(?:<|&lt;)sharp[ \t](?:[^<>&\n]|&(?:quot|amp|apos);)*(?:>|&gt;)`)
	sharpID  = regexp.MustCompile(`\sid=(?:"|'|&quot;)` + sessionRefID + `(?:"|'|&quot;)`)
)

// MapSessionRefs rewrites only the target of a session link, leaving its label,
// surrounding markup and code examples as written.
func MapSessionRefs(text string, f func(id string) string) string {
	if !strings.Contains(text, "ir:session/") && !strings.Contains(text, "sharp") {
		return text
	}
	replace := func(s string, re *regexp.Regexp) string {
		var b strings.Builder
		last := 0
		for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
			b.WriteString(s[last:m[2]])
			b.WriteString(f(s[m[2]:m[3]]))
			last = m[3]
		}
		if last == 0 {
			return s
		}
		b.WriteString(s[last:])
		return b.String()
	}
	return outsideCode(text, func(s string) string {
		s = replace(s, sessionLink)
		return sharpTag.ReplaceAllStringFunc(s, func(tag string) string { return replace(tag, sharpID) })
	})
}

// SplitAts is text cut at the <at> written in it (outside code): words, tag, words, tag… (an
// even index is words, an odd one a tag), for one who writes the words and the tags apart.
func SplitAts(text string) []string {
	if !strings.Contains(text, "<at") || strings.Contains(text, "\x00") {
		return []string{text}
	}
	cut := outsideCode(text, func(s string) string {
		return replaceAtElements(s, func(raw string, _ Element) string {
			return "\x00" + raw + "\x00"
		})
	})
	return strings.Split(cut, "\x00")
}

// Ats are the <at> elements written in text, outside code, in order: whom its words name the
// way Satori does (id, name, type "all", role).
func Ats(text string) []Element {
	if !strings.Contains(text, "<at") {
		return nil
	}
	var out []Element
	outsideCode(text, func(s string) string {
		replaceAtElements(s, func(raw string, el Element) string {
			out = append(out, el)
			return raw
		})
		return s
	})
	return out
}

// atName is e, if it is an <at> whose id name knows, named so: as text it is then "@name". The
// one place an <at> takes its name, for what is said (WithNames) and as words (AtWords).
func atName(e Element, name func(id string) string) Element {
	if e.Type != "at" || name == nil || e.Attr("id") == "" {
		return e
	}
	if n := name(e.Attr("id")); n != "" {
		e.Attrs = append(slices.DeleteFunc(slices.Clone(e.Attrs), func(a Attr) bool { return a.Key == "name" }), Attr{Key: "name", Value: n})
	}
	return e
}

// WithNames is text with each <at id> that has no name (outside code) named as name knows it:
// Satori's <at id name>, so every reader, here, on another Iridium or a platform's bot, shows the
// name without knowing the id (an <at> of another Iridium's person was "@<node>/<login>" in the
// list's last words).
func WithNames(text string, name func(id string) string) string {
	return MapAts(text, func(e Element) string {
		if e.Attr("name") == "" {
			e = atName(e, name)
		}
		return String([]Element{e})
	})
}

// outsideCode applies f to the parts of Markdown text outside fenced blocks and CommonMark inline
// code spans. Unmatched backtick runs are preserved as literal text without poisoning later prose.
func outsideCode(text string, f func(string) string) string {
	var b strings.Builder
	n := len(text)
	i := 0
	plainStart := 0
	atLineStart := true
	var fenceChar byte
	fenceLen := 0
	fenceIndent := 0

	flushPlain := func(to int) {
		if to > plainStart {
			b.WriteString(f(text[plainStart:to]))
		}
		plainStart = to
	}

	for i < n {
		if atLineStart {
			if fenceLen == 0 {
				if ch, rLen, indent, lineEnd, ok := parseFenceOpen(text, i, false); ok {
					flushPlain(i)
					fenceChar, fenceLen, fenceIndent = ch, rLen, indent
					b.WriteString(text[i:lineEnd])
					i = lineEnd
					plainStart = i
					atLineStart = true
					continue
				}
			} else if lineEnd, ok := parseFenceClose(text, i, fenceChar, fenceLen, fenceIndent); ok {
				fenceChar, fenceLen, fenceIndent = 0, 0, 0
				b.WriteString(text[i:lineEnd])
				i = lineEnd
				plainStart = i
				atLineStart = true
				continue
			}
		}
		if fenceLen > 0 {
			nl := strings.IndexByte(text[i:], '\n')
			if nl < 0 {
				b.WriteString(text[i:])
				plainStart = n
				break
			}
			b.WriteString(text[i : i+nl+1])
			i += nl + 1
			plainStart = i
			atLineStart = true
			continue
		}
		if text[i] == '`' {
			k := i
			for k < n && text[k] == '`' {
				k++
			}
			if end := findClosingBackticks(text, k, k-i); end >= 0 {
				flushPlain(i)
				b.WriteString(text[i:end])
				i = end
				plainStart = i
			} else {
				i = k
			}
			atLineStart = false
			continue
		}
		atLineStart = text[i] == '\n'
		i++
	}
	flushPlain(n)
	return b.String()
}
