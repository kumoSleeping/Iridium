package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReferencedLinkIDsScansMessagesInputsProfilesAndMemories(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "iridium.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := s.db.Exec(`INSERT INTO channel_messages (channel, seq, author, kind, text, data, at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"ch-1", 1, "user-1", "user",
		"see ![plot](ir:aaaaaaaaaa) and <img src=\"internal:node/u/files/ch-1/bbbbbbbbbb\"/>",
		`{"files":[{"ref":"cccccccccc","name":"doc.pdf","path":"/tmp/doc.pdf"}]}`,
		1000,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO inputs (id, session, terminal, text, state, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		"in-1", "sess-1", "web", "queued attachment [a](ir:dddddddddd)", "queued", 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO profiles (key, intro, persona, avatar, background, at) VALUES (?, ?, ?, ?, ?, ?)`,
		"c:sess-1", "intro ir:eeeeeeeeee", "persona /links/ffffffffff", "ir:gggggggggg", "", 1000); err != nil {
		t.Fatal(err)
	}

	refs, err := s.ReferencedLinkIDs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"aaaaaaaaaa",
		"bbbbbbbbbb",
		"cccccccccc",
		"dddddddddd",
		"eeeeeeeeee",
		"ffffffffff",
		"gggggggggg",
	} {
		if !refs[want] {
			t.Errorf("expected link ID %q to be referenced, got %v", want, refs)
		}
	}
	if refs["hhhhhhhhhh"] {
		t.Errorf("unexpected unreferenced link ID in %v", refs)
	}
}

func TestAutoMaintainAndIncrementalVacuum(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "iridium.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := t.Context()
	stats0, err := st.DBStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats0.AutoVacuum != 2 {
		t.Fatalf("new DB auto_vacuum = %d, want 2 (INCREMENTAL)", stats0.AutoVacuum)
	}

	nowRef := time.Now()
	oldOutbox := nowRef.Add(-48 * time.Hour).UnixMilli()
	freshOutbox := nowRef.Add(-1 * time.Hour).UnixMilli()
	oldCall := nowRef.Add(-10 * 24 * time.Hour).UnixMilli()
	freshCall := nowRef.Add(-2 * 24 * time.Hour).UnixMilli()
	oldInput := nowRef.Add(-45 * 24 * time.Hour).UnixMilli()
	freshInput := nowRef.Add(-5 * 24 * time.Hour).UnixMilli()

	big := strings.Repeat("x", 64<<10)
	for i := range 16 {
		if _, err := st.db.ExecContext(ctx, `INSERT INTO outbox (plugin, chat, type, data, at) VALUES ('satori', 'c', 'ev', ?, ?)`, big, oldOutbox+int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.db.ExecContext(ctx, `INSERT INTO outbox (plugin, chat, type, data, at) VALUES ('satori', 'c', 'ev', 'keep', ?)`, freshOutbox); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, `INSERT INTO calls (session, channel, open, at) VALUES ('s1', 'c1', 0, ?), ('s1', 'c1', 0, ?), ('s1', 'c1', 1, ?)`, oldCall, freshCall, oldCall); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, `INSERT INTO inputs (id, session, terminal, text, state, created_at) VALUES ('in-old', 's1', 'web', ?, 'sent', ?), ('in-fresh', 's1', 'web', 'ok', 'sent', ?), ('in-queued', 's1', 'web', 'wait', 'queued', ?)`, big, oldInput, freshInput, oldInput); err != nil {
		t.Fatal(err)
	}

	beforeStats, err := st.DBStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AutoMaintainAt(ctx, nowRef); err != nil {
		t.Fatal(err)
	}
	afterStats, err := st.DBStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if afterStats.PageCount >= beforeStats.PageCount {
		t.Fatalf("incremental vacuum did not shrink pages: before=%d after=%d freelist=%d", beforeStats.PageCount, afterStats.PageCount, afterStats.FreelistCount)
	}

	var outboxN, callsN, inputsN int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox`).Scan(&outboxN); err != nil || outboxN != 1 {
		t.Fatalf("outbox remaining = %d (%v), want 1", outboxN, err)
	}
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM calls`).Scan(&callsN); err != nil || callsN != 2 {
		t.Fatalf("calls remaining = %d (%v), want 2 (fresh closed + open)", callsN, err)
	}
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM inputs`).Scan(&inputsN); err != nil || inputsN != 2 {
		t.Fatalf("inputs remaining = %d (%v), want 2 (fresh sent + queued)", inputsN, err)
	}

	// Verify Store.Vacuum upgrades a legacy auto_vacuum=NONE DB permanently to INCREMENTAL.
	legacyPath := filepath.Join(dir, "legacy.db")
	if err := os.WriteFile(legacyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	legacySt, err := Open(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer legacySt.Close()
	if _, err := legacySt.db.ExecContext(ctx, `PRAGMA auto_vacuum = NONE; VACUUM;`); err != nil {
		t.Fatal(err)
	}
	if s1, err := legacySt.DBStats(ctx); err != nil || s1.AutoVacuum != 0 {
		t.Fatalf("expected legacy auto_vacuum=0, got %+v (%v)", s1, err)
	}
	if err := legacySt.Vacuum(ctx); err != nil {
		t.Fatal(err)
	}
	if s2, err := legacySt.DBStats(ctx); err != nil || s2.AutoVacuum != 2 {
		t.Fatalf("Vacuum did not enable auto_vacuum=INCREMENTAL: got %+v (%v)", s2, err)
	}
}
