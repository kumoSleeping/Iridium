package store

import (
	"path/filepath"
	"testing"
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
