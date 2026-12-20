//go:build windows

package netproxy

import (
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	regNotifyChangeName    = 0x00000001
	regNotifyChangeLastSet = 0x00000004
	internetSettingsKey    = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
)

var procRegNotify = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegNotifyChangeKeyValue")

type proxySnapshot struct {
	enable       uint64
	hasEnable    bool
	server       string
	override     string
	autoConfig   string
	connSettings string
}

func readSnapshot(key registry.Key) proxySnapshot {
	var s proxySnapshot
	if v, _, err := key.GetIntegerValue("ProxyEnable"); err == nil {
		s.enable = v
		s.hasEnable = true
	}
	s.server, _, _ = key.GetStringValue("ProxyServer")
	s.override, _, _ = key.GetStringValue("ProxyOverride")
	s.autoConfig, _, _ = key.GetStringValue("AutoConfigURL")
	if sub, err := registry.OpenKey(key, "Connections", registry.QUERY_VALUE); err == nil {
		if b, _, err := sub.GetBinaryValue("DefaultConnectionSettings"); err == nil {
			s.connSettings = string(b)
		}
		_ = sub.Close()
	}
	return s
}

func watchChanges(onChange func()) {
	go func() {
		key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsKey, registry.QUERY_VALUE|registry.NOTIFY)
		if err != nil {
			return
		}
		defer key.Close()

		ev, err := windows.CreateEvent(nil, 0, 0, nil)
		if err != nil {
			return
		}
		defer windows.CloseHandle(ev)

		const filter = regNotifyChangeName | regNotifyChangeLastSet
		prev := readSnapshot(key)
		for {
			// Arm before reading so a change racing with the read still wakes us.
			r, _, _ := procRegNotify.Call(uintptr(key), 1, filter, uintptr(ev), 1)
			if r != 0 {
				return
			}
			next := readSnapshot(key)
			if next != prev {
				prev = next
				onChange()
			}
			st, err := windows.WaitForSingleObject(ev, windows.INFINITE)
			if err != nil || st != windows.WAIT_OBJECT_0 {
				return
			}
		}
	}()
}
