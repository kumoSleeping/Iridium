package agentlogin

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"

	_ "modernc.org/sqlite"

	"github.com/kumoSleeping/iridium/internal/api"
)

func openCodeSource(w Where) source {
	data := w.env("OPENCODE_DATA_DIR")
	if data == "" {
		data = filepath.Join(w.dir("XDG_DATA_HOME", ".local", "share"), "opencode")
	}
	s := source{openCodeDB: filepath.Join(data, "opencode.db"), env: []string{"OPENCODE_CONFIG_CONTENT", "OPENCODE_CONFIG", "OPENCODE_CONFIG_DIR", "OPENCODE_DATA_DIR", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "OPENCODE_API_KEY", "OPENCODE_GO_API_KEY"}}
	for _, dir := range []string{filepath.Join(w.dir("XDG_CONFIG_HOME", ".config"), "opencode"), w.env("OPENCODE_CONFIG_DIR")} {
		if dir != "" {
			for _, name := range []string{"config.json", "opencode.json", "opencode.jsonc"} {
				s.stamped = append(s.stamped, filepath.Join(dir, name))
			}
		}
	}
	if path := w.env("OPENCODE_CONFIG"); path != "" {
		s.stamped = append(s.stamped, path)
	}
	return s
}

// OpenCode 2 keeps credentials in SQLite. Read only active login metadata,
// never credential values. Session writes to the same DB must not invalidate
// the model catalog; providers other than Go must not change its quota login.
func (m *Marker) openCodeMarks(path string) marked {
	stamps := []string{path, stamp(path), stamp(path + "-wal")}
	if stamps[1] == "-" {
		return marked{}
	}
	m.mu.Lock()
	k, ok := m.known[api.AgentOpenCode]
	m.mu.Unlock()
	if ok && slices.Equal(stamps, k.stamps) {
		return k
	}
	u := url.URL{Path: filepath.ToSlash(path)}
	db, err := sql.Open("sqlite", "file:"+u.EscapedPath()+"?mode=ro&_pragma=busy_timeout(100)")
	if err != nil {
		return marked{}
	}
	defer db.Close()
	rows, err := db.Query("SELECT integration_id,id,time_updated FROM credential WHERE active=1 AND integration_id IS NOT NULL ORDER BY integration_id,id")
	if err != nil {
		return marked{}
	}
	defer rows.Close()
	k = marked{stamps: stamps}
	catalog := hmac.New(sha256.New, m.key)
	for rows.Next() {
		var provider, id string
		var updated int64
		if rows.Scan(&provider, &id, &updated) != nil {
			return marked{}
		}
		entry := []byte(provider + "\x00" + id + "\x00" + strconv.FormatInt(updated, 10) + "\x00")
		catalog.Write(entry)
		if provider == "opencode-go" {
			mac := hmac.New(sha256.New, m.key)
			mac.Write(entry)
			k.provider = hex.EncodeToString(mac.Sum(nil)[:16])
		}
	}
	if rows.Err() != nil {
		return marked{}
	}
	k.fields = hex.EncodeToString(catalog.Sum(nil))
	m.mu.Lock()
	if m.known == nil {
		m.known = map[api.Agent]marked{}
	}
	m.known[api.AgentOpenCode] = k
	m.mu.Unlock()
	return k
}
