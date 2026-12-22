package sessions

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/kumoSleeping/iridium/internal/fault"
)

// A cause crosses to another Iridium as itself, whatever its wire code was before.
func TestFaultCrosses(t *testing.T) {
	for _, k := range fault.All() {
		b, err := json.Marshal(errOf(fmt.Errorf("doing it: %w", fault.New(k, "why"))))
		if err != nil {
			t.Fatal(err)
		}
		var e Err
		if err := json.Unmarshal(b, &e); err != nil {
			t.Fatal(err)
		}
		if got := fault.Of(e.err()); !got.Is(k) {
			t.Errorf("%s came as %v", k.Code, got)
		}
	}
}

// Not connected is told apart: the link itself down, or up with the sessions connection down.
func TestOffline(t *testing.T) {
	up := false
	r := &Remote{Linked: func() bool { return up }}
	if got := fault.Of(r.offErr()); !got.Is(fault.NodeOffline) {
		t.Errorf("link down: %v", got)
	}
	up = true
	if got := fault.Of(r.offErr()); !got.Is(fault.NodeSessionsDown) {
		t.Errorf("link up: %v", got)
	}
}
