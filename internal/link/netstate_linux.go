//go:build linux

package link

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"syscall"
)

func readPlatformNets() []netIface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	gwByName := linuxDefaultGateways()
	macByIfaceIP := linuxNeighbors()

	var out []netIface
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		var prefixes []netip.Prefix
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			addr, ok := netip.AddrFromSlice(ipn.IP)
			if !ok {
				continue
			}
			addr = addr.Unmap()
			ones, _ := ipn.Mask.Size()
			prefixes = append(prefixes, netip.PrefixFrom(addr, ones))
		}
		ni := netIface{Name: ifc.Name, NetName: ifc.Name, Addrs: prefixes}
		if gws := gwByName[ifc.Name]; len(gws) > 0 {
			ni.HasGW = true
			for _, gw := range gws {
				if mac := macByIfaceIP[neighborKey{iface: ifc.Name, ip: gw}]; mac != "" {
					ni.GW = mac
					break
				}
			}
		}
		out = append(out, ni)
	}
	return out
}

type neighborKey struct {
	iface string
	ip    netip.Addr
}

func linuxDefaultGateways() map[string][]netip.Addr {
	out := map[string][]netip.Addr{}
	if f, err := os.Open("/proc/net/route"); err == nil {
		sc := bufio.NewScanner(f)
		sc.Scan() // header
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 8 || fields[1] != "00000000" || fields[7] != "00000000" {
				continue
			}
			flags, _ := strconv.ParseUint(fields[3], 16, 32)
			const (
				rtfUp      = 0x1
				rtfGateway = 0x2
			)
			if flags&(rtfUp|rtfGateway) != rtfUp|rtfGateway {
				continue
			}
			b, err := hex.DecodeString(fields[2])
			if err != nil || len(b) != 4 {
				continue
			}
			// /proc/net/route stores IPv4 in host byte order.
			var v [4]byte
			binary.NativeEndian.PutUint32(v[:], binary.BigEndian.Uint32(b))
			gw := netip.AddrFrom4(v)
			if !gw.IsUnspecified() {
				out[fields[0]] = append(out[fields[0]], gw)
			}
		}
		_ = f.Close()
	}
	if f, err := os.Open("/proc/net/ipv6_route"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 10 || fields[0] != "00000000000000000000000000000000" || fields[1] != "00" {
				continue
			}
			b, err := hex.DecodeString(fields[4])
			if err != nil || len(b) != 16 {
				continue
			}
			gw := netip.AddrFrom16([16]byte(b))
			if !gw.IsUnspecified() {
				out[fields[9]] = append(out[fields[9]], gw)
			}
		}
		_ = f.Close()
	}
	return out
}

func linuxNeighbors() map[neighborKey]string {
	out := map[neighborKey]string{}
	if f, err := os.Open("/proc/net/arp"); err == nil {
		sc := bufio.NewScanner(f)
		sc.Scan() // header
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 6 {
				continue
			}
			flags, _ := strconv.ParseUint(strings.TrimPrefix(fields[2], "0x"), 16, 32)
			const atfCom = 0x2
			if flags&atfCom == 0 || fields[3] == "00:00:00:00:00:00" {
				continue
			}
			ip, err := netip.ParseAddr(fields[0])
			if err != nil {
				continue
			}
			out[neighborKey{iface: fields[5], ip: ip.Unmap()}] = strings.ToLower(fields[3])
		}
		_ = f.Close()
	}
	// Supplement with Netlink RTM_GETNEIGH (captures IPv6 NDP neighbors too).
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	nameByIdx := map[int]string{}
	for _, ifc := range ifaces {
		nameByIdx[ifc.Index] = ifc.Name
	}
	rib, err := syscall.NetlinkRIB(syscall.RTM_GETNEIGH, syscall.AF_UNSPEC)
	if err != nil {
		return out
	}
	msgs, err := syscall.ParseNetlinkMessage(rib)
	if err != nil {
		return out
	}
	const (
		ndmsgLen  = 12
		ndaDst    = 1
		ndaLLAddr = 2
	)
	for _, msg := range msgs {
		if msg.Header.Type != syscall.RTM_NEWNEIGH || len(msg.Data) < ndmsgLen {
			continue
		}
		ifIdx := int(int32(binary.LittleEndian.Uint32(msg.Data[4:8])))
		ifName := nameByIdx[ifIdx]
		if ifName == "" {
			continue
		}
		var dst netip.Addr
		var mac string
		for rest := msg.Data[ndmsgLen:]; len(rest) >= 4; {
			attrLen := int(binary.LittleEndian.Uint16(rest[0:2]))
			attrType := binary.LittleEndian.Uint16(rest[2:4]) & 0x3fff
			if attrLen < 4 || attrLen > len(rest) {
				break
			}
			val := rest[4:attrLen]
			switch attrType {
			case ndaDst:
				if a, ok := netip.AddrFromSlice(val); ok {
					dst = a.Unmap()
				}
			case ndaLLAddr:
				if len(val) == 6 && !allZero(val) {
					mac = strings.ToLower(net.HardwareAddr(val).String())
				}
			}
			aligned := (attrLen + 3) &^ 3
			if aligned >= len(rest) {
				break
			}
			rest = rest[aligned:]
		}
		if dst.IsValid() && mac != "" {
			out[neighborKey{iface: ifName, ip: dst}] = mac
		}
	}
	return out
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}
