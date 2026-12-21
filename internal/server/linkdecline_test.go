package server

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
)

// 不接受此共享 (kumo #440): B declines a group A shares, and A's link shares it no more; a link
// sharing all keeps sharing all (B's grant as it was), that one declined.
func TestLinkDecline(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	rm := pairLink(t, a, b)
	g, err := a.s.st.AddWorkspace("g", filepath.Join(a.work, "g"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := a.s.st.AddWorkspace("h", filepath.Join(a.work, "h"))
	if err != nil {
		t.Fatal(err)
	}
	id := a.s.links.List()[0].ID
	decline := func(gid int64) {
		t.Helper()
		path := fmt.Sprintf("/v1/internal/nodes/%s/guilds/%d/decline", rm.App, gid)
		// B learns A's share a moment after A's change.
		for end := time.Now().Add(10 * time.Second); ; {
			code := b.do("socket", "POST", path, nil, nil)
			if code == 200 {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("decline %d: %d", gid, code)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	decline(h)
	l, _ := a.s.links.Get(id)
	if !slices.Equal(l.Declined, []int64{h}) || l.Shares(h) || !l.Shares(g) {
		t.Fatalf("after declining h: %+v", l)
	}
	// A group made later is shared; B's grant is not touched.
	k, err := a.s.st.AddWorkspace("k", filepath.Join(a.work, "k"))
	if err != nil {
		t.Fatal(err)
	}
	if l, _ = a.s.links.Get(id); !l.Shares(k) {
		t.Fatalf("a new group not shared: %+v", l)
	}
	// Re-enabled by A's Member: shared again.
	a.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+id, api.ServerLinkPatch{Declined: &[]int64{}}, nil)
	if l, _ = a.s.links.Get(id); len(l.Declined) != 0 || !l.Shares(h) {
		t.Fatalf("re-enabled: %+v", l)
	}
}
