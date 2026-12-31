package files

import (
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/pathsafe"
)

// A link copies the file: the reply shows it as it was, the original changed or gone; any session
// may show it; a page's blocks get it among their files.
func TestLinkCopies(t *testing.T) {
	r := newRig(t)
	src := r.file("out/chart.png", "picture one")
	l, err := r.s.Link("s1", src)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimPrefix(l.Link, "ir:")
	if !IsLink(id) || l.Markdown != "![chart.png](ir:"+id+")" || l.File.Kind != api.FileKindImage || l.File.Path != l.Link || l.File.Ref != id || l.File.Sha256 == "" {
		t.Fatalf("link: %+v", l)
	}
	// The same file again: the same link; changed: a new one.
	if again, _ := r.s.Link("s1", src); again.Link != l.Link {
		t.Errorf("again: %s, was %s", again.Link, l.Link)
	}
	os.WriteFile(src, []byte("picture two"), 0o600)
	os.Chtimes(src, time.Now(), time.Now().Add(time.Second))
	next, _ := r.s.Link("s1", src)
	if next.Link == l.Link {
		t.Error("a changed file kept its link")
	}
	// After a restart, the same link.
	if after, _ := New(Options{State: r.state, Guard: r.s.o.Guard, Sessions: r.fs}).Link("s1", src); after.Link != next.Link {
		t.Errorf("after a restart: %s, was %s", after.Link, next.Link)
	}
	os.Remove(src)
	p, err := r.s.Lookup("s2", id)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "picture one" {
		t.Errorf("copy: %q", b)
	}
	w := httptest.NewRecorder()
	r.s.ServeFile(w, httptest.NewRequest("GET", "/x?download", nil), p)
	if d := w.Header().Get("Content-Disposition"); !strings.Contains(d, "chart.png") || w.Body.String() != "picture one" {
		t.Errorf("served: %q %q", d, w.Body.String())
	}
	// Annotate: what the agent said links it; an id nobody gave is not a file.
	blocks := []api.Block{{Kind: api.BlockKindAssistant, Text: "Here:\n\n![a chart](ir:" + id + ") and [x](ir:aaaaaaaaaa)\n```\nir:" + id + "\n```"}}
	r.s.AnnotateBlocks("s2", "", blocks)
	if f := blocks[0].Files; len(f) != 1 || f[0].Ref != id || f[0].Name != "chart.png" || f[0].Path != "ir:"+id {
		t.Errorf("annotated: %+v", f)
	}
	// Records outlive a restart.
	again := New(Options{State: r.state, Guard: r.s.o.Guard, Sessions: r.fs})
	if p2, err := again.Linked(id); err != nil || p2 != p {
		t.Errorf("after a restart: %q %v", p2, err)
	}
	if _, err := again.Linked("aaaaaaaaaa"); !errors.Is(err, ErrNoRef) {
		t.Errorf("unknown: %v", err)
	}
}

// A file too large to copy is given where it is, until it changes; the guard holds.
func TestLinkLargeAndDenied(t *testing.T) {
	r := newRig(t)
	big := r.file("big.bin", "")
	if err := os.Truncate(big, linkCopyMax+1); err != nil {
		t.Fatal(err)
	}
	l, err := r.s.Link("", big)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimPrefix(l.Link, "ir:")
	if p, err := r.s.Linked(id); err != nil || p != big || l.Markdown != "[big.bin](ir:"+id+")" {
		t.Fatalf("large: %q %v %s", p, err, l.Markdown)
	}
	if _, err := os.Stat(filepath.Join(r.state, "links", id)); !os.IsNotExist(err) {
		t.Error("a large file was copied")
	}
	os.Truncate(big, 3)
	if _, err := r.s.Linked(id); !errors.Is(err, ErrChanged) {
		t.Errorf("changed: %v", err)
	}
	os.MkdirAll(filepath.Join(r.root, "secret"), 0o700)
	os.WriteFile(filepath.Join(r.root, "secret", "key"), []byte("k"), 0o600)
	if _, err := r.s.Link("s1", filepath.Join(r.root, "secret", "key")); !errors.Is(err, pathsafe.ErrDenied) {
		t.Errorf("denied: %v", err)
	}
	if _, err := r.s.Link("s1", filepath.Join(r.work, "gone.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
	if _, err := r.s.Link("s1", r.work); !errors.Is(err, ErrNotFile) {
		t.Errorf("a directory: %v", err)
	}
}

func TestLinksAndDropLinks(t *testing.T) {
	text := "A ![shot](ir:abcdefghij) then [the log](ir:bcdefghijk), ir:abcdefghij again, ir:short1 no.\n```\n[x](ir:cdefghijkl)\n```"
	if got := Links(text); !reflect.DeepEqual(got, []string{"abcdefghij", "bcdefghijk"}) {
		t.Errorf("links: %v", got)
	}
	got := DropLinks(text, map[string]bool{"abcdefghij": true, "bcdefghijk": true, "cdefghijkl": true})
	want := "A  then the log, ir:abcdefghij again, ir:short1 no.\n```\n[x](ir:cdefghijkl)\n```"
	if got != want {
		t.Errorf("drop:\n got %q\nwant %q", got, want)
	}
}

// A link of a file elsewhere (LinkFrom): copied whole, the same again while it is the same; not
// one of fewer bytes than it said, nor one past linkCopyMax.
func TestLinkFrom(t *testing.T) {
	r := newRig(t)
	at := time.UnixMilli(1_700_000_000_000)
	l, err := r.s.LinkFrom("s1", "pc:/home/k/plot.png", "plot.png", 5, at, strings.NewReader("12345"))
	if err != nil || !strings.HasPrefix(l.Markdown, "![plot.png](ir:") || l.File.Size != 5 {
		t.Fatalf("link: %+v %v", l, err)
	}
	again, err := r.s.LinkFrom("s1", "pc:/home/k/plot.png", "plot.png", 5, at, strings.NewReader("other"))
	if err != nil || again.Link != l.Link {
		t.Fatalf("again: %+v %v", again, err)
	}
	if p, err := r.s.Linked(strings.TrimPrefix(l.Link, "ir:")); err != nil {
		t.Fatal(err)
	} else if b, _ := os.ReadFile(p); string(b) != "12345" {
		t.Fatalf("given: %q", b)
	}
	if _, err := r.s.LinkFrom("s1", "pc:/home/k/short.png", "short.png", 9, at, strings.NewReader("123")); !errors.Is(err, ErrChanged) {
		t.Fatalf("short: %v", err)
	}
	if _, err := r.s.LinkFrom("s1", "pc:/big", "big.bin", linkCopyMax+1, at, strings.NewReader("")); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("too large: %v", err)
	}
}

// Each read returning data costs a round trip, up to one piece at a time.
type linkSource struct {
	strings.Reader
	trips int
}

func (*linkSource) Pieces() int { return 128 << 10 }

func (s *linkSource) Read(p []byte) (int, error) {
	n, err := s.Reader.Read(p[:min(len(p), s.Pieces())])
	if n > 0 {
		s.trips++
	}
	return n, err
}

func TestLinkFromRemotePieces(t *testing.T) {
	r := newRig(t)
	src := &linkSource{}
	data := strings.Repeat("x", 2*src.Pieces()) + "end"
	src.Reset(data)
	l, err := r.s.LinkFrom("s1", "pc:/big.bin", "big.bin", int64(len(data)), time.Now(), src)
	if err != nil {
		t.Fatal(err)
	}
	if src.trips != 3 {
		t.Errorf("two full pieces and a tail took %d round trips, want 3", src.trips)
	}
	if p, err := r.s.Linked(l.File.Ref); err != nil {
		t.Fatal(err)
	} else if b, err := os.ReadFile(p); err != nil || string(b) != data {
		t.Fatalf("linked copy: %d bytes, %v", len(b), err)
	}
}

func TestProtectedLinkIDsAndForgetLinksCacheEviction(t *testing.T) {
	r := newRig(t)
	directSrc := r.file("direct.png", "direct-1to1")
	chanSrc := r.file("chan.png", "orphan-channel-upload")

	directLink, err := r.s.Link("direct-sess", directSrc)
	if err != nil {
		t.Fatal(err)
	}
	chanLink, err := r.s.Link("chan-1", chanSrc)
	if err != nil {
		t.Fatal(err)
	}
	directID := strings.TrimPrefix(directLink.Link, "ir:")
	chanID := strings.TrimPrefix(chanLink.Link, "ir:")

	if err := r.s.keepVisualization("codex-sess", "/tmp/viz.html", "vvvvvvvvvv"); err != nil {
		t.Fatal(err)
	}

	prot, err := r.s.ProtectedLinkIDs(func(sid string) bool {
		return sid == "direct-sess"
	})
	if err != nil {
		t.Fatal(err)
	}
	if !prot[directID] || !prot["vvvvvvvvvv"] {
		t.Fatalf("expected direct session link %s and visualization vvvvvvvvvv protected, got %v", directID, prot)
	}
	if prot[chanID] {
		t.Fatalf("channel upload %s should not be marked session-protected, got %v", chanID, prot)
	}

	// Simulate GC deleting chanID from disk and calling ForgetLinks: cache must evict chanID so
	// Linked returns ErrNoRef and re-linking chanSrc copies the file fresh without ENOENT.
	if err := os.Remove(filepath.Join(r.state, "links", chanID+".json")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(r.state, "links", chanID)); err != nil {
		t.Fatal(err)
	}
	r.s.ForgetLinks(chanID)
	if _, err := r.s.Linked(chanID); !errors.Is(err, ErrNoRef) {
		t.Fatalf("Linked after ForgetLinks = %v, want ErrNoRef", err)
	}
	relinked, err := r.s.Link("chan-1", chanSrc)
	if err != nil {
		t.Fatalf("re-Link after ForgetLinks: %v", err)
	}
	p, err := r.s.Linked(strings.TrimPrefix(relinked.Link, "ir:"))
	if err != nil {
		t.Fatalf("Linked on relinked copy: %v", err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "orphan-channel-upload" {
		t.Fatalf("relinked payload = %q, %v", b, err)
	}
}
