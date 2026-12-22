package procmon

import (
	"golang.org/x/sys/windows"
	"unsafe"
)

var (
	kernel32  = windows.NewLazySystemDLL("kernel32.dll")
	getMemory = kernel32.NewProc("K32GetProcessMemoryInfo")
	getIO     = kernel32.NewProc("GetProcessIoCounters")
)

type processReader struct {
	wantTree bool
	children map[int][]int
}

// Take one process table snapshot for all targets in this pass.
func (r *processReader) list() {
	r.children = make(map[int][]int)
	h, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err := windows.Process32First(h, &entry); err == nil; err = windows.Process32Next(h, &entry) {
		p := int(entry.ParentProcessID)
		r.children[p] = append(r.children[p], int(entry.ProcessID))
	}
}

type memoryCounters struct {
	size, faults     uint32
	peak, workingSet uintptr
	_                [6]uintptr
}

type ioCounters struct {
	_                  [3]uint64
	read, write, other uint64
}

func ticks(t windows.Filetime) uint64 {
	return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime)
}

func (r *processReader) read(pid int) (c counters, ok bool) {
	if r.wantTree && r.children == nil {
		r.list()
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	if err != nil {
		h, err = windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if err != nil {
			return
		}
	}
	defer windows.CloseHandle(h)
	var created, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exit, &kernel, &user) != nil || ticks(exit) != 0 {
		return
	}
	c.start = ticks(created)
	c.cpuNS = (ticks(kernel) + ticks(user)) * 100
	c.children = r.children[pid]
	var mem memoryCounters
	mem.size = uint32(unsafe.Sizeof(mem))
	if result, _, _ := getMemory.Call(uintptr(h), uintptr(unsafe.Pointer(&mem)), uintptr(mem.size)); result != 0 {
		c.mem = uint64(mem.workingSet)
	}
	var io ioCounters
	if result, _, _ := getIO.Call(uintptr(h), uintptr(unsafe.Pointer(&io))); result != 0 {
		c.read, c.write, c.hasIO = io.read, io.write, true
	}
	return c, true
}
