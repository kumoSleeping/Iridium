//go:build !linux && !darwin && !windows

package link

func readPlatformNets() []netIface { return nil }
