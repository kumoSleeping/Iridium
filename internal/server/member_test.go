package server

import (
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/store"
)

// Bash alone (kumo #810): a friend with the host's terminals, files and agents, who still sees
// only the channels of its groups, and manages nothing.
func TestBashWithinGroups(t *testing.T) {
	t.Parallel()
	l := start(t)
	s := l.s
	mine, err := s.st.AddWorkspace("mine", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := s.st.AddWorkspace("theirs", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for ch, g := range map[string]int64{"in-mine": mine, "in-theirs": theirs} {
		if err := s.ch.Create(store.Channel{ID: ch}); err != nil {
			t.Fatal(err)
		}
		if err := s.st.Assign(ch, g, true); err != nil {
			t.Fatal(err)
		}
	}
	friend, err := s.gate().CreateWebLogin("friend")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setHostAccess(friend.ID, store.Access{Bash: true, Guilds: []int64{mine}, Harness: []string{"codex"}}); err != nil {
		t.Fatal(err)
	}
	c := caller{Identity: s.gate().IdentityOf(friend)}
	if a := s.can(c.Identity, store.Host); !a.Bash || a.Admin || a.All {
		t.Fatalf("its grant: %+v", a)
	}
	if !s.nonGuestAt(c, "in-mine") || s.nonGuestAt(c, "in-theirs") {
		t.Fatal("Bash where it sees: its groups' channels alone")
	}
	got := s.filterSessions(c, []api.Session{{ID: "in-mine", Workspace: mine}, {ID: "in-theirs", Workspace: theirs}})
	if len(got) != 1 || got[0].ID != "in-mine" {
		t.Fatalf("sessions seen: %+v", got)
	}
	if s.panel(c) {
		t.Fatal("Bash alone manages")
	}
	if use, _ := s.agentRights(c, api.AgentCodex); !use {
		t.Fatal("codex, in its Harness")
	}
	if use, _ := s.agentRights(c, api.AgentClaude); use {
		t.Fatal("claude, out of its Harness")
	}
}
