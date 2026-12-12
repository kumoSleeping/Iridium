package desktop

import (
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo"
)

// What waits on your yes or no (kumo, 2026-12-01; docs/app.md "审批"): an Iridium's page tells
// the app the approvals there (railstatus.ts, with the rail's lamps); one not popped up before
// comes up in a small window of its own in the corner where the system's notifications are: top
// right on a Mac (and Linux), bottom right on Windows. It shows that Iridium's own page of them
// (web/src/approve.tsx, #/approve): one at a time, the next as one is answered; none left, it
// closes. Approvals of several Iridiums wait their turn, one window at a time.
//
// Not the system's own notification: the one mygo shows has a title and words, no keys to
// approve or refuse with (and keys of one's own there need the system's notification frameworks
// called directly, with cgo on Windows' side). An ordinary window, made when one is wanted and
// closed after, as the request panel (ask.go): no frameless one on a Mac, no transparent one,
// none made ahead and hidden (docs/app.md "应用页面").

// approveName is the page's name (bridge.go named): not one of the windows' Iridiums' (shows).
const approveName = "approve"

// The window's size.
const approveW, approveH = 380, 236

// approvalQueue tracks pending approvals per Iridium so one notification window opens at a time.
type approvalQueue struct {
	mu    sync.Mutex
	seen  map[string]map[string]bool // by Iridium: the approvals popped up already
	queue []string                   // Iridiums with one not popped up yet, in turn
	win   *mygo.Window
	at    string // the Iridium the window shows
}

// approvalsSaid: server's page says what waits on you there (ids). A new one, and none on
// screen: its window comes up; one there already: that Iridium waits its turn.
func (u *ui) approvalsSaid(server string, ids []string) {
	if u.approving.note(server, ids) {
		go u.nextApproval()
	}
}

// note keeps what server says waits there: whether one is new (not told before); one
// not popped up yet puts its Iridium in the queue, unless shown or there already.
func (q *approvalQueue) note(server string, ids []string) (fresh bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.seen == nil {
		q.seen = map[string]map[string]bool{}
	}
	// By id: popped up (true), or told and waiting its turn (false).
	seen := q.seen[server]
	now := map[string]bool{}
	waits := false
	for _, id := range ids {
		v, had := seen[id]
		// Its Iridium's window up: the page there shows it, the next of them.
		v = v || q.at == server
		now[id] = v
		fresh = fresh || !had
		waits = waits || !v
	}
	q.seen[server] = now // those no longer waiting forgotten
	if waits && q.at != server && !slices.Contains(q.queue, server) {
		q.queue = append(q.queue, server)
	}
	return fresh
}

// take is the next Iridium in the queue, its approvals marked popped up, and it the one
// shown; "": none, or a window up already.
func (q *approvalQueue) take() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.win != nil || q.at != "" || len(q.queue) == 0 {
		return ""
	}
	server := q.queue[0]
	q.queue = q.queue[1:]
	for id := range q.seen[server] {
		q.seen[server][id] = true
	}
	q.at = server
	return server
}

// setWindow records the active approval window.
func (q *approvalQueue) setWindow(win *mygo.Window) {
	q.mu.Lock()
	q.win = win
	q.mu.Unlock()
}

// clearWindow marks the active approval window closed if it still matches win.
func (q *approvalQueue) clearWindow(win *mygo.Window) {
	q.mu.Lock()
	if q.win == win {
		q.win, q.at = nil, ""
	}
	q.mu.Unlock()
}

// nextApproval opens the window for the next Iridium waiting its turn, if none is up; from any
// goroutine, as the request panel's (ask.go).
func (u *ui) nextApproval() {
	server := u.approving.take()
	if server == "" {
		return
	}

	localCookie(server, appLog())
	c, _ := loadConfig()
	x, y := approveCorner(approveW, approveH)
	win := mygo.NewWindow(approveWindowOpts(server, x, y, c.Zoom))
	guard(win.Page(), originOf(server))
	u.named(win.Page(), approveName)
	win.OnClose(func(*mygo.CloseEvent) {
		u.approving.clearWindow(win)
		go u.nextApproval()
	})
	u.approving.setWindow(win)
	// Show without activating so typing or pressing Enter in another window never hits Allow by mistake.
	win.ShowInactive()
	appLog()("approvals of %s: their window", server)
}

// approveWindowOpts builds the options for an approval notification window: hidden on creation so
// nextApproval can display it via ShowInactive without stealing keyboard focus.
func approveWindowOpts(server string, x, y int, zoom float64) mygo.WindowOptions {
	return bare(mygo.WindowOptions{
		Title: "Iridium", URL: themed(strings.TrimSuffix(server, "/") + "/#/approve"),
		Page:  pageOptions(originOf(server), css(pageCSS)+pageJS, zoom),
		Width: approveW, Height: approveH, X: x, Y: y,
		Hidden: true, DisableResize: true, AlwaysOnTop: true, DisableMaximize: true, DisableMinimize: true,
	})
}

// approveCorner is where a w by h window goes: the corner of the main screen's work area where
// the system's notifications come, 12 points in from its edges.
func approveCorner(w, h int) (x, y int) {
	wa := mygo.Screen.PrimaryDisplay().WorkArea
	if wa.Width <= 0 || wa.Height <= 0 {
		return 0, 0 // none known: mygo centres it
	}
	return cornerIn(wa, w, h, runtime.GOOS)
}

// cornerIn is approveCorner's place in work area wa on system goos: top right, bottom right on
// Windows.
func cornerIn(wa mygo.Rectangle, w, h int, goos string) (x, y int) {
	const gap = 12
	x = wa.X + wa.Width - w - gap
	y = wa.Y + gap
	if goos == "windows" {
		y = wa.Y + wa.Height - h - gap
	}
	return max(x, wa.X), max(y, wa.Y)
}
