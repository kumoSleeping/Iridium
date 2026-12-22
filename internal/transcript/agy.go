package transcript

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
	_ "modernc.org/sqlite"

	"github.com/kumoSleeping/iridium/internal/api"
)

// OpenAgySubagent reads a subagent's own record. agy 1.5.32 runs it in the parent's process, with no ACP stream of
// its own. Its conversations/<id>.db holds one protobuf per step. Read only
// the fields also shown in ACP, never the model's generation metadata.
func OpenAgySubagent(path string, tool func(string, json.RawMessage) (string, any)) *File {
	f := OpenAs(path, func(off int64, raw []byte, max int, _ Sources) []api.Block {
		return agyBlocks(off, raw, max, tool)
	}, nil)
	f.agy = &agyIndex{}
	return f
}

// AgyDB opens the live store read-only, including uncheckpointed WAL entries.
func AgyDB(path string) (*sql.DB, error) {
	u := url.URL{Path: filepath.ToSlash(path)}
	return sql.Open("sqlite", "file:"+u.EscapedPath()+"?mode=ro&_pragma=busy_timeout(1000)")
}

// agyField follows a path of length-delimited protobuf fields. A missing
// or incomplete field contributes nothing, never the enclosing blob.
func agyField(b []byte, path ...protowire.Number) []byte {
	for _, key := range path {
		v := agyValue(b, key, protowire.BytesType)
		b, _ = protowire.ConsumeBytes(v)
	}
	return b
}

func agyValue(b []byte, key protowire.Number, kind protowire.Type) []byte {
	for len(b) > 0 {
		k, t, n := protowire.ConsumeTag(b)
		if n < 0 {
			break
		}
		b = b[n:]
		if k == key && t == kind {
			return b
		}
		n = protowire.ConsumeFieldValue(k, t, b)
		if n < 0 {
			break
		}
		b = b[n:]
	}
	return nil
}

func agyInt(b []byte, k protowire.Number) int64 {
	n, _ := protowire.ConsumeVarint(agyValue(b, k, protowire.VarintType))
	return int64(n)
}

func agyTime(meta []byte, field protowire.Number) int64 {
	stamp := agyField(meta, field)
	return agyInt(stamp, 1)*1000 + agyInt(stamp, 2)/1e6
}

// AgyDispatch identifies the dispatch by the parent's call embedded in
// the child's first agent_message, even for several children with one role.
func AgyDispatch(path, parent string) (id, role string) {
	db, err := AgyDB(path)
	if err != nil {
		return
	}
	defer db.Close()
	var b []byte
	if db.QueryRow("SELECT step_payload FROM steps WHERE idx=0 AND step_type=101").Scan(&b) != nil {
		return
	}
	ref := agyField(b, 114, 4, 12, 1)
	call := agyField(ref, 3)
	if string(agyField(ref, 1)) != parent || string(agyField(call, 2)) != "invoke_subagent" {
		return
	}
	var args struct{ Role, TypeName string }
	_ = json.Unmarshal(agyField(call, 3), &args)
	return string(agyField(call, 1)), cmp.Or(args.Role, args.TypeName)
}

// AgyModelTokens holds cumulative token counts extracted from an Antigravity subagent's
// gen_metadata rows for one model.
type AgyModelTokens struct {
	Input     int
	Output    int
	CacheRead int
}

// AgyGenUsage sums generation token usage per model from conversations/<id>.db's gen_metadata
// rows starting at fromIdx, returning the next idx so subsequent reads never double-count.
func AgyGenUsage(path string, fromIdx int64) (nextIdx int64, byModel map[string]AgyModelTokens, err error) {
	nextIdx = fromIdx
	db, err := AgyDB(path)
	if err != nil {
		return nextIdx, nil, err
	}
	defer db.Close()
	rows, err := db.Query("SELECT idx, data FROM gen_metadata WHERE idx >= ? ORDER BY idx", fromIdx)
	if err != nil {
		return nextIdx, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var idx int64
		var raw sql.RawBytes
		if err := rows.Scan(&idx, &raw); err != nil {
			return nextIdx, byModel, err
		}
		nextIdx = max(nextIdx, idx+1)
		m1 := agyField(raw, 1)
		if len(m1) == 0 {
			continue
		}
		u := agyField(m1, 4)
		if len(u) == 0 {
			continue
		}
		in, out, cr := int(agyInt(u, 2)), int(agyInt(u, 3)), int(agyInt(u, 5))
		if in <= 0 && out <= 0 && cr <= 0 {
			continue
		}
		model := strings.TrimSpace(string(agyField(m1, 19)))
		if model == "" {
			model = strings.TrimSpace(string(agyField(m1, 21)))
		}
		if byModel == nil {
			byModel = map[string]AgyModelTokens{}
		}
		cur := byModel[model]
		cur.Input += in
		cur.Output += out
		cur.CacheRead += cr
		byModel[model] = cur
	}
	return nextIdx, byModel, rows.Err()
}

const (
	agyUser     = 14
	agyResponse = 15
	agyMessage  = 101
	agyTool     = 132
)

// A call is updated in place, sometimes after many intervening steps.
// Index its start and its result separately so After can deliver both.
// Only the index stays in memory. entry.n is the SQLite row number here.
type agyIndex struct {
	next    int64
	pending map[int64]bool // whether the call has already been shown
}

func (f *File) indexAgy() error {
	db, err := AgyDB(f.path)
	if err != nil {
		return err
	}
	defer db.Close()
	a := f.agy
	// Only revisit unfinished rows. An async command can outlive many
	// large reads, whose payloads need not cross the SQLite boundary again.
	query := "SELECT idx,step_type,status,step_payload FROM steps WHERE idx>=?"
	args := []any{a.next}
	if len(a.pending) > 0 {
		query += " OR idx IN (?" + strings.Repeat(",?", len(a.pending)-1) + ")"
		for i := range a.pending {
			args = append(args, i)
		}
	}
	rows, err := db.Query(query+" ORDER BY idx", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	type event struct {
		entry
		at     int64
		result bool
	}
	var added []event
	next := a.next
	pending := map[int64]bool{}
	for rows.Next() {
		var i, kind, status int64
		var raw sql.RawBytes
		if err := rows.Scan(&i, &kind, &status, &raw); err != nil {
			return err
		}
		next = max(next, i+1)
		// 3 is complete, 6 and 7 ended unsuccessfully. A reply being
		// streamed (8) or a running tool (2) can still change in place.
		complete := status == 3 || status == 6 || status == 7
		if !complete {
			if status == 5 {
				continue
			} // compacted
			pending[i] = a.pending[i]
			if kind != agyTool {
				continue
			}
		}
		meta := agyField(raw, 5)
		start := agyTime(meta, 1)
		end := cmp.Or(agyTime(meta, 8), start)
		add := func(at int64, result bool, msgs, blocks uint16) {
			added = append(added, event{entry: entry{n: int32(i), msgs: msgs, blocks: blocks}, at: at, result: result})
		}
		switch kind {
		case agyTool:
			if len(agyField(meta, 4, 1)) == 0 || len(agyField(meta, 4, 2)) == 0 {
				continue
			}
			if !a.pending[i] {
				add(cmp.Or(agyTime(meta, 7), start), false, 0, 1)
				if !complete {
					pending[i] = true
				}
			}
			if complete {
				add(end, true, 0, 1)
			}
		case agyUser, agyMessage:
			add(start, false, 1, 1)
		case agyResponse:
			// A response containing only calls has no prose of its own.
			var msgs, blocks uint16
			if len(agyField(raw, 20, 1)) != 0 {
				msgs, blocks = 1, 1
			}
			if len(agyField(raw, 20, 3)) != 0 {
				blocks++
			}
			if blocks > 0 {
				add(end, false, msgs, blocks)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	a.next, a.pending = next, pending
	slices.SortStableFunc(added, func(x, y event) int { return cmp.Compare(x.at, y.at) })
	for _, e := range added {
		// Even positions are messages and calls, odd ones their results.
		e.off = (f.size + 1) &^ 1
		if e.result {
			e.off = f.size | 1
		}
		f.lines = append(f.lines, e.entry)
		f.size = e.off + 1
	}
	return nil
}

func agyLines(path string) (lineReader, func() error, error) {
	db, err := AgyDB(path)
	if err != nil {
		return lineReader{}, nil, err
	}
	stmt, err := db.Prepare("SELECT step_payload FROM steps WHERE idx=?")
	if err != nil {
		db.Close()
		return lineReader{}, nil, err
	}
	// Usually the call and result are adjacent, from the same payload.
	var last int32
	var b []byte
	return lineReader{line: func(e entry) ([]byte, error) {
		if b == nil || e.n != last {
			if err := stmt.QueryRow(e.n).Scan(&b); err != nil {
				return nil, err
			}
			last = e.n
		}
		return b, nil
	}}, func() error {
		stmt.Close()
		return db.Close()
	}, nil
}

func agyBlocks(off int64, raw []byte, max int, tool func(string, json.RawMessage) (string, any)) []api.Block {
	meta := agyField(raw, 5)
	start := agyTime(meta, 1)
	end := cmp.Or(agyTime(meta, 8), start)
	var blocks []api.Block
	add := func(b api.Block) {
		b.At = fmt.Sprintf("%d.%d", off, len(blocks))
		blocks = append(blocks, b)
	}
	say := func(kind api.BlockKind, text []byte) {
		if strings.TrimSpace(string(text)) == "" {
			return
		}
		b := api.Block{Kind: kind, Time: start, Text: string(text)}
		if kind == api.BlockKindThinking {
			b.Text, b.Length = clip(b.Text, max)
		}
		add(b)
	}
	switch agyInt(raw, 1) {
	case agyUser:
		say(api.BlockKindUser, agyField(raw, 19, 2))
	case agyMessage:
		say(api.BlockKindUser, agyField(raw, 114, 1))
	case agyResponse:
		say(api.BlockKindThinking, agyField(raw, 20, 3))
		say(api.BlockKindAssistant, agyField(raw, 20, 1))
	case agyTool:
		call := agyField(meta, 4)
		id := string(agyField(call, 1))
		if off%2 == 0 {
			name, input := tool(string(agyField(call, 2)), agyField(call, 3))
			j, _ := json.Marshal(input)
			in, n := formatToolInput(j, max)
			add(api.Block{Kind: api.BlockKindTool, Time: cmp.Or(agyTime(meta, 7), start), ID: id, Name: name, Input: in, Length: n})
		} else {
			text := cmp.Or(string(agyField(raw, 140, 2, 1)), string(agyField(raw, 31, 2)))
			text, n := clip(text, max)
			add(api.Block{Kind: api.BlockKindResult, Time: end, ID: id, Text: text, Length: n, Error: agyInt(raw, 4) != 3})
		}
	}
	return blocks
}
