package procmon

import (
	"sync"

	"github.com/ebitengine/purego"
)

// Layout of rusage_info_v4 in XNU's bsd/sys/resource.h. Reserve the
// complete structure even though we only need the fields through v2.
type usageV4 struct {
	uuid                   [16]byte
	user, system           uint64
	_                      [5]uint64
	footprint, start, exit uint64
	_                      [6]uint64
	read, write            uint64
	_                      [17]uint64
}

type procAPI struct {
	usage     func(int32, int32, *usageV4) int32
	children  func(int32, *int32, int32) int32
	nsPerTick float64
}

var loadProc = sync.OnceValue(func() *procAPI {
	lib, err := purego.Dlopen("/usr/lib/libproc.dylib", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil
	}
	usage, err := purego.Dlsym(lib, "proc_pid_rusage")
	if err != nil {
		return nil
	}
	children, err := purego.Dlsym(lib, "proc_listchildpids")
	if err != nil {
		return nil
	}
	api := &procAPI{}
	purego.RegisterFunc(&api.usage, usage)
	purego.RegisterFunc(&api.children, children)
	var timebase func(*[2]uint32) int32
	purego.RegisterLibFunc(&timebase, purego.RTLD_DEFAULT, "mach_timebase_info")
	var tb [2]uint32
	if timebase(&tb) != 0 || tb[1] == 0 {
		return nil
	}
	api.nsPerTick = float64(tb[0]) / float64(tb[1])
	return api
})

type processReader struct {
	wantTree bool
	buf      []int32
}

func (r *processReader) read(pid int) (c counters, ok bool) {
	api := loadProc()
	var u usageV4
	if api == nil || api.usage(int32(pid), 4, &u) != 0 || u.exit != 0 {
		return
	}
	c.start = u.start
	c.mem = u.footprint
	c.cpuNS = uint64(float64(u.user+u.system) * api.nsPerTick)
	c.read, c.write, c.hasIO = u.read, u.write, true
	c.physRead, c.physWrite = u.read, u.write

	if r.buf == nil {
		r.buf = make([]int32, 32)
	}
	for {
		// libproc takes a capacity in bytes but returns a PID count.
		n := int(api.children(int32(pid), &r.buf[0], int32(len(r.buf)*4)))
		if n <= 0 {
			break
		}
		if n < len(r.buf) {
			for _, child := range r.buf[:n] {
				c.children = append(c.children, int(child))
			}
			break
		}
		r.buf = make([]int32, 2*len(r.buf))
	}
	return c, true
}
