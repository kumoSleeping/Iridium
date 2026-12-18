package machineid

import (
	"os"
	"regexp"
	"strings"

	"github.com/kumoSleeping/iridium/internal/gate"
)

var unsafeName = regexp.MustCompile(`[^\p{L}\p{N}_-]+`)

// Name is this machine's default name, a node's and an app login's alike (docs/node.md "名字"):
// its host name as a name may be (gate.MaxNameLen at most); machine where that is no name (none
// left, a reserved one, one letter).
func Name() string {
	h, _ := os.Hostname()
	h = strings.TrimSuffix(strings.TrimSuffix(h, ".local"), ".LOCAL")
	h = unsafeName.ReplaceAllString(h, "-")
	if r := []rune(h); len(r) > gate.MaxNameLen {
		h = string(r[:gate.MaxNameLen])
	}
	n, err := gate.NormalizeName(h)
	if err != nil {
		return "machine"
	}
	return n
}
