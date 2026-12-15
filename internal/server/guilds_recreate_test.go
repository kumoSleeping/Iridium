package server

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
)

// Removing a group frees its name and its folder: the same group can be made again by hand.
func TestGuildMadeAgainAfterDelete(t *testing.T) {
	t.Parallel()
	l := startWith(t, withStartedDiscover(t))
	const groups = "/v1/internal/guilds"
	var first api.Workspace
	l.want(200, "web", "POST", groups, api.NewGuild{Name: "A"}, &first)
	l.want(200, "web", "DELETE", groups+"/"+strconv.FormatInt(first.ID, 10), nil, nil)
	var again api.Workspace
	l.want(200, "web", "POST", groups, api.NewGuild{Name: "A"}, &again)
	if again.Name != "A" || again.Path != "" {
		t.Fatalf("unbound group made again: %+v (was %+v)", again, first)
	}

	dir := filepath.Join(l.work, "A")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var bound api.Workspace
	l.want(200, "web", "POST", groups, api.NewGuild{Name: "A", Path: atHost(dir)}, &bound)
	l.want(200, "web", "DELETE", groups+"/"+strconv.FormatInt(bound.ID, 10), nil, nil)
	var rebound api.Workspace
	l.want(200, "web", "POST", groups, api.NewGuild{Name: "A", Path: atHost(dir)}, &rebound)
	if rebound.Name != "A" || rebound.Path != dir {
		t.Fatalf("bound group made again: %+v (was %+v)", rebound, bound)
	}
}
