//go:build windows

package platform

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows has no SIGTERM. A process that takes stop requests (NotifyStop) waits on an event named
// after its pid, which AskStop sets: what SIGTERM is for a holder and its supervisor elsewhere.

func stopEvent(pid int) *uint16 { return pidEvent("stop", pid) }

func pidEvent(what string, pid int) *uint16 {
	p, _ := windows.UTF16PtrFromString(fmt.Sprintf(`Local\iridium-%s-%d`, what, pid))
	return p
}

// NotifyStop sends syscall.SIGTERM on c each time AskStop is called for this process, and
// os.Interrupt for Ctrl+C or Ctrl+Break at its console. Like signal.Notify it never blocks.
func NotifyStop(c chan<- os.Signal) {
	signal.Notify(c, os.Interrupt)
	notifyEvent(c, syscall.SIGTERM, stopEvent(os.Getpid()))
}

// notifyEvent sends sig on c each time the event is set.
func notifyEvent(c chan<- os.Signal, sig os.Signal, name *uint16) {
	// An event left by a gone process of the same pid is taken over (ERROR_ALREADY_EXISTS).
	ev, _ := windows.CreateEvent(nil, 0, 0, name)
	if ev == 0 {
		return
	}
	go func() {
		for {
			if r, err := windows.WaitForSingleObject(ev, windows.INFINITE); err != nil || r != windows.WAIT_OBJECT_0 {
				return
			}
			select {
			case c <- sig:
			default:
			}
		}
	}()
}

// stacksAsked stands for SIGUSR1, which Windows has not.
type stacksAsked struct{}

func (stacksAsked) Signal()        {}
func (stacksAsked) String() string { return "stacks asked" }

// NotifyStacks sends on c each time AskStacks is called for this process.
func NotifyStacks(c chan<- os.Signal) {
	notifyEvent(c, stacksAsked{}, pidEvent("stacks", os.Getpid()))
}

// AskStacks asks process pid where it stands (internal/daemon).
func AskStacks(pid int) error { return setEvent(pidEvent("stacks", pid)) }

func setEvent(name *uint16) error {
	h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.SetEvent(h)
}

// AskStop asks process pid to end, as SIGTERM would. A process that is gone is no error.
func AskStop(pid int) error {
	if err := setEvent(stopEvent(pid)); err != nil && Alive(pid) {
		return fmt.Errorf("process %d takes no stop requests: %w", pid, err)
	}
	return nil
}

// Alive says whether process pid runs.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		// Access denied: it is there, someone else's.
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(h)
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

// TerminatePID ends process pid at once with code.
func TerminatePID(pid int, code uint32) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		if !Alive(pid) {
			return nil
		}
		return err
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, code)
}

// ProcessStart identifies a running process even when its PID can be reused.
func ProcessStart(pid int) (uint64, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return 0, os.ErrNotExist
	}
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(h)
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return 0, err
	}
	status, err := windows.WaitForSingleObject(h, 0)
	if err != nil {
		return 0, err
	}
	if status == windows.WAIT_OBJECT_0 {
		return 0, os.ErrNotExist
	}
	return uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime), nil
}

// Job is a Windows job object: what a process group (and a session's leader) is elsewhere, the
// processes a stop or a kill reaches, children and theirs included.
type Job struct{ h windows.Handle }

func jobName(name string) *uint16 {
	if name == "" {
		return nil
	}
	p, _ := windows.UTF16PtrFromString(`Local\iridium-job-` + name)
	return p
}

// NewJob makes a job, named when name is not "" (so OpenJob finds it from another process).
// killOnClose: its processes end with its last handle, the process that made it ending.
func NewJob(name string, killOnClose bool) (*Job, error) {
	h, err := windows.CreateJobObject(nil, jobName(name))
	if err != nil {
		return nil, err
	}
	if killOnClose {
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
			windows.CloseHandle(h)
			return nil, err
		}
	}
	return &Job{h: h}, nil
}

var procOpenJobObject = windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenJobObjectW")

// NewWrapperJob makes a job whose process ends with this one, but not what that process starts: they
// are in no job of it.
func NewWrapperJob() (*Job, error) {
	j, err := NewJob("", false)
	if err != nil {
		return nil, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK
	if _, err := windows.SetInformationJobObject(j.h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		j.Close()
		return nil, err
	}
	return j, nil
}

// OpenJob is the job NewJob named name, from another process.
func OpenJob(name string) (*Job, error) {
	const access = 0x1F001F // JOB_OBJECT_ALL_ACCESS
	r, _, err := procOpenJobObject.Call(access, 0, uintptr(unsafe.Pointer(jobName(name))))
	if r == 0 {
		return nil, err
	}
	return &Job{h: windows.Handle(r)}, nil
}

// Weigh gives the job an equal part of the CPU with the others in the same job round it: what one
// leaves idle the others have.
func (j *Job) Weigh() error {
	return j.set(windows.JobObjectCpuRateControlInformation, cpuRate{flags: cpuRateEnable | cpuRateWeight, value: 5})
}

// Limit is the most all of the job may use, 0 for no limit: memory given to it (no process in it
// is given more), and cores.
func (j *Job) Limit(l Limits) error {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if l.Memory > 0 {
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_JOB_MEMORY
		info.JobMemoryLimit = uintptr(l.Memory)
	}
	// Of 10000 for all the machine's: which is no limit (Windows takes no rate of 0).
	rate := cpuRate{flags: cpuRateEnable | cpuRateHardCap, value: 10000}
	if l.CPU > 0 {
		rate.value = uint32(min(max(l.CPU*10000/runtime.NumCPU(), 1), 10000))
	}
	_, err := windows.SetInformationJobObject(j.h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return errors.Join(err, j.set(windows.JobObjectCpuRateControlInformation, rate))
}

// cpuRate is JOBOBJECT_CPU_RATE_CONTROL_INFORMATION.
type cpuRate struct{ flags, value uint32 }

const (
	cpuRateEnable  = 1
	cpuRateWeight  = 2
	cpuRateHardCap = 4
)

func (j *Job) set(class uint32, rate cpuRate) error {
	_, err := windows.SetInformationJobObject(j.h, class, uintptr(unsafe.Pointer(&rate)), uint32(unsafe.Sizeof(rate)))
	return err
}

// Add puts process pid in the job. Its children started after this are in it too.
func (j *Job) Add(pid int) error {
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(p)
	return windows.AssignProcessToJobObject(j.h, p)
}

// Active is how many processes of the job still run.
func (j *Job) Active() int {
	var info struct {
		TotalUserTime, TotalKernelTime, ThisPeriodTotalUserTime, ThisPeriodTotalKernelTime int64
		TotalPageFaultCount, TotalProcesses, ActiveProcesses, TotalTerminatedProcesses     uint32
	}
	if err := windows.QueryInformationJobObject(j.h, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); err != nil {
		return 0
	}
	return int(info.ActiveProcesses)
}

// Kill ends every process of the job at once.
func (j *Job) Kill(code uint32) error { return windows.TerminateJobObject(j.h, code) }

func (j *Job) Close() error { return windows.CloseHandle(j.h) }
