//go:build !linux && !darwin && !windows

package procmon

type processReader struct {
	wantTree bool
}

func (*processReader) read(int) (counters, bool) { return counters{}, false }
