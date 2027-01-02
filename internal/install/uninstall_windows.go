package install

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/kumoSleeping/iridium/internal/macapp"
	"github.com/kumoSleeping/iridium/internal/osnotice"
)

// installedImage excludes other copies, helper programs and everything under state.
func installedImage(prefix, path string) bool {
	if !strings.EqualFold(filepath.Dir(path), prefix) {
		return false
	}
	name := strings.ToLower(filepath.Base(path))
	if name == exeName || name == exeName+".prev" {
		return true
	}
	suffix, ok := strings.CutPrefix(name, exeName+".old.")
	if !ok {
		return false
	}
	_, err := strconv.ParseUint(suffix, 10, 64)
	return err == nil
}

// stopImage checks and terminates the same process handle, even if a PID is reused. stopped: it was
// one of the installation's.
func stopImage(prefix string, pid uint32) (stopped bool, err error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return false, nil
	} // Already gone or owned by another user.
	defer windows.CloseHandle(h)
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil || !installedImage(prefix, windows.UTF16ToString(buf[:n])) {
		return false, nil
	}
	if err := windows.TerminateProcess(h, 0); err != nil {
		return true, err
	}
	status, err := windows.WaitForSingleObject(h, 5000)
	if err != nil {
		return true, err
	}
	if status != windows.WAIT_OBJECT_0 {
		return true, fmt.Errorf("waiting for process %d", pid)
	}
	return true, nil
}

// stopApp leaves the uninstaller itself and any other installation running. It looks again till
// none is left: they start one another (the logon task's process the runtime, that one the server).
func stopApp(prefix string) error {
	for range 10 {
		if stopped, err := stopRound(prefix); err != nil || !stopped {
			return err
		}
	}
	return errors.New("Iridium keeps starting again")
}

func stopRound(prefix string) (stopped bool, err error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(snap)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	for err = windows.Process32First(snap, &p); err == nil; err = windows.Process32Next(snap, &p) {
		if p.ProcessID == windows.GetCurrentProcessId() || !strings.HasPrefix(strings.ToLower(windows.UTF16ToString(p.ExeFile[:])), exeName) {
			continue
		}
		one, e := stopImage(prefix, p.ProcessID)
		if e != nil {
			return stopped, e
		}
		stopped = stopped || one
	}
	if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return stopped, nil
	}
	return stopped, err
}

// UninstallApp removes the current user's desktop installation. Inno Setup removes program files,
// shortcuts and its own Add/Remove Programs entry after cleanup; the built-in installer removes its
// files itself. purge also deletes Iridium's own data, including credentials and caches.
func UninstallApp(purge bool) error {
	self, err := ownExecutable()
	if err != nil {
		return err
	}
	if managed := managedProgramDir(); managed != "" {
		return launchManagedUninstaller(managed, purge)
	}
	prefix := filepath.Dir(self)
	if !installedImage(prefix, self) {
		if prefix, err = defaultProgramDir(); err != nil {
			return err
		}
		if !fileExists(filepath.Join(prefix, exeName)) {
			if legacy, lerr := legacyAppDir(); lerr == nil && fileExists(filepath.Join(legacy, exeName)) {
				prefix = legacy
			}
		}
	}
	link, err := startMenuLink()
	if err != nil {
		return err
	}
	return uninstallApp(prefix, link, "iridium", purge)
}

// launchManagedUninstaller hands a direct `iridium uninstall --app` to Inno's uninstaller, which
// removes program files, shortcuts and its Apps & Features entry, then runs the helper with
// --from-setup. --purge is passed through as a switch the uninstaller reads silently.
func launchManagedUninstaller(prefix string, purge bool) error {
	unins := filepath.Join(prefix, "unins000.exe")
	if !fileExists(unins) {
		return fmt.Errorf("the uninstaller is missing at %s", unins)
	}
	args := []string{"/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART"}
	if purge {
		args = append(args, "/PURGE")
	}
	cmd := exec.Command(unins, args...)
	cmd.Dir = os.TempDir()
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// CleanupManagedInstall is the helper half called by the Inno uninstaller via
// `uninstall --app --from-setup`. It never launches the uninstaller again.
func CleanupManagedInstall(purge bool) error {
	self, err := ownExecutable()
	if err != nil {
		return err
	}
	prefix := filepath.Dir(self)
	if !isManaged(prefix) {
		return errors.New("this is not an Inno Setup installation")
	}
	return uninstallManaged(prefix, purge)
}

// uninstallManaged is the application-owned half of an Inno Setup uninstall: stop Iridium's
// processes and logon task, remove the PATH entry, and optionally delete user data. Inno then
// removes the program directory, shortcuts and its Apps & Features entry.
func uninstallManaged(prefix string, purge bool) error {
	_, task, err := appTask("iridium")
	if err != nil {
		return err
	}
	if task != "" && installedImage(prefix, task) {
		if _, err := runTask("/Delete", "/TN", "iridium", "/F"); err != nil {
			return err
		}
		if err := os.Remove(unitFile("iridium")); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := stopApp(prefix); err != nil {
		return err
	}
	if err := userPath(prefix, false); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(prefix, "ir.cmd")); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := removeLegacyRegistration(prefix); err != nil {
		return err
	}
	osnotice.Forget(macapp.ID)
	// Remove the top-level Start menu link left by the built-in installer. Inno removes its own
	// Start menu folder and optional desktop entry on completion.
	if p, err := startMenuLink(); err == nil {
		_ = os.Remove(p)
	}
	if purge {
		return purgeUserData()
	}
	return nil
}

func removeLegacyRegistration(prefix string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, uninstallKey, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	loc, _, _ := k.GetStringValue("InstallLocation")
	k.Close()
	if !strings.EqualFold(filepath.Clean(loc), filepath.Clean(prefix)) {
		return nil
	}
	if err := registry.DeleteKey(registry.CURRENT_USER, uninstallKey); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// purgeUserData removes Iridium's own profile data. Other programs' agent transcripts (Claude
// Code, Codex, pi, DSH, agy, OpenCode) are not under these paths and are never deleted.
func purgeUserData() error {
	local := os.Getenv("LOCALAPPDATA")
	roaming, _ := os.UserConfigDir()
	temp := os.Getenv("TEMP")
	if temp == "" {
		temp = os.TempDir()
	}
	dirs := []string{
		filepath.Join(local, "Iridium"),
		filepath.Join(roaming, "Iridium"),
		filepath.Join(local, "ir-cu"),
		filepath.Join(temp, "ir-shadow"),
	}
	seen := map[string]bool{}
	for _, dir := range dirs {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		dir = filepath.Clean(dir)
		key := strings.ToLower(dir)
		if seen[key] {
			continue
		}
		seen[key] = true
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	return nil
}

func uninstallApp(prefix, link, unit string, purge bool) error {
	_, task, err := appTask(unit)
	if err != nil {
		return err
	}
	if task != "" && installedImage(prefix, task) {
		// Stop only verified process handles, never an arbitrary task by name.
		if _, err := runTask("/Delete", "/TN", unit, "/F"); err != nil {
			return err
		}
		if err := os.Remove(unitFile(unit)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := stopApp(prefix); err != nil {
		return err
	}
	if err := userPath(prefix, false); err != nil {
		return err
	}
	if err := registry.DeleteKey(registry.CURRENT_USER, uninstallKey); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	osnotice.Forget(macapp.ID)
	for _, p := range []string{link, filepath.Join(prefix, "ir.cmd")} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if purge {
		dataRoot, rootErr := legacyAppDir()
		if rootErr == nil && !strings.EqualFold(filepath.Clean(prefix), filepath.Clean(dataRoot)) {
			if err := purgeUserData(); err != nil {
				return err
			}
		} else {
			user, err := os.UserConfigDir()
			if err != nil {
				return err
			}
			local := os.Getenv("LOCALAPPDATA")
			for _, dir := range []string{
				filepath.Join(user, "Iridium"), filepath.Join(prefix, "state"), filepath.Join(prefix, "join"),
				filepath.Join(prefix, "cache"), filepath.Join(local, "ir-cu"), filepath.Join(os.TempDir(), "ir-shadow"),
			} {
				if err := os.RemoveAll(dir); err != nil {
					return err
				}
			}
		}
	}
	return removeImages(prefix)
}

// updateFile recognizes only the installer's and updater's top-level side files.
func updateFile(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case exeName + ".back", exeName + ".trial", exeName + ".refused", exeName + ".next":
		return true
	}
	return strings.HasPrefix(name, ".iridium-install-") ||
		strings.HasPrefix(name, ".iridium-update-") ||
		strings.HasPrefix(name, ".iridium-restore-")
}

// Windows keeps the running image locked. Rename it before scheduling deletion
// so a reinstall at the original path cannot be removed by the delayed command.
func removeImages(prefix string) error {
	entries, err := os.ReadDir(prefix)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	for _, e := range entries {
		path := filepath.Join(prefix, e.Name())
		if e.IsDir() || (!installedImage(prefix, path) && !updateFile(e.Name())) {
			continue
		}
		if !strings.EqualFold(path, self) {
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	if installedImage(prefix, self) {
		name := exeName + ".old." + strconv.Itoa(os.Getpid())
		if err := os.Rename(self, filepath.Join(prefix, name)); err != nil {
			return err
		}
		system, err := windows.GetSystemDirectory()
		if err != nil {
			return err
		}
		// Only a generated numeric filename reaches cmd. Never recursively
		// remove the install directory: it contains user data.
		line := "for /L %i in (1,1,10) do @if exist Iridium\\" + name + " (del /q Iridium\\" + name + " 2>nul & if exist Iridium\\" + name + " %SystemRoot%\\System32\\ping.exe -n 2 127.0.0.1 >nul)"
		cmd := exec.Command(filepath.Join(system, "cmd.exe"))
		cmd.Dir = filepath.Dir(prefix)
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, CmdLine: "cmd.exe /d /c (" + line + ") & rd Iridium 2>nul"}
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	}
	if err := os.Remove(prefix); err != nil && !errors.Is(err, windows.ERROR_DIR_NOT_EMPTY) {
		return err
	}
	return nil
}
