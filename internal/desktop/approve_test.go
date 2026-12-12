package desktop

import (
	"testing"

	"github.com/egoist/mygo"
)

// The window of approvals (approve.go): an Iridium comes up for one not popped up before, once;
// another waits its turn; the corner is where the system's notifications are.
func TestApprovalsQueue(t *testing.T) {
	const a, b = "https://a.example", "https://b.example"
	var q approvalQueue
	if !q.note(a, []string{"step:s:1"}) {
		t.Fatal("a new one, not fresh")
	}
	if q.note(a, []string{"step:s:1"}) {
		t.Fatal("the same again, fresh")
	}
	if got := q.take(); got != a {
		t.Fatalf("shown: %q", got)
	}
	if q.note(a, []string{"step:s:1"}) {
		t.Fatal("shown, said again: fresh")
	}
	if !q.note(b, []string{"step:t:1"}) || q.take() != "" {
		t.Fatal("b: fresh, waiting its turn while a is up")
	}
	// A second one in a while its window is up: there, the next in it; not again after.
	if !q.note(a, []string{"step:s:1", "step:s:2"}) {
		t.Fatal("a second one in a: not fresh")
	}
	q.clearWindow(nil) // a's window closed
	if got := q.take(); got != b {
		t.Fatalf("next: %q", got)
	}
	q.clearWindow(nil)
	if got := q.take(); got != "" {
		t.Fatalf("a again, its new one shown in its window: %q", got)
	}
	if !q.note(a, []string{"step:s:2", "step:s:3"}) || q.take() != a {
		t.Fatal("a third one in a, its window closed: a again")
	}

	wa := mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 875}
	if x, y := cornerIn(wa, 380, 236, "darwin"); x != 1048 || y != 37 {
		t.Errorf("a Mac's: %d %d", x, y)
	}
	if x, y := cornerIn(mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040}, 380, 236, "windows"); x != 1528 || y != 792 {
		t.Errorf("Windows': %d %d", x, y)
	}
	opts := approveWindowOpts("https://a.example", 10, 20, 1.1)
	if !opts.Hidden || !opts.AlwaysOnTop || !opts.DisableResize {
		t.Fatalf("approveWindowOpts must start hidden and stay always-on-top without resizing: %+v", opts)
	}
}
