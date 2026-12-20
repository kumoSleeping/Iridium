//go:build darwin

package link

import (
	"net"
	"net/netip"
	"strings"

	"golang.org/x/net/route"
)

const rtfLLInfo = 0x400

func readPlatformNets() []netIface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	gwByIdx, macByIdxIP := darwinRoutesAndNeighbors()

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
		if gws := gwByIdx[ifc.Index]; len(gws) > 0 {
			ni.HasGW = true
			for _, gw := range gws {
				if mac := macByIdxIP[darwinNeighKey{idx: ifc.Index, ip: gw}]; mac != "" {
					ni.GW = mac
					break
				}
			}
		}
		out = append(out, ni)
	}
	return out
}

type darwinNeighKey struct {
	idx int
	ip  netip.Addr
}

func darwinRoutesAndNeighbors() (map[int][]netip.Addr, map[darwinNeighKey]string) {
	gwByIdx := map[int][]netip.Addr{}
	macs := map[darwinNeighKey]string{}

	rib, err := route.FetchRIB(0, route.RIBTypeRoute, 0)
	if err != nil {
		return gwByIdx, macs
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, rib)
	if err != nil {
		return gwByIdx, macs
	}
	for _, m := range msgs {
		rm, ok := m.(*route.RouteMessage)
		if !ok || len(rm.Addrs) < 2 {
			continue
		}
		dst, ok := routeAddrIP(rm.Addrs[0])
		if !ok {
			continue
		}
		// Neighbor entry (RTF_LLINFO) mapping IP -> LinkAddr MAC.
		if rm.Flags&rtfLLInfo != 0 {
			if la, ok := rm.Addrs[1].(*route.LinkAddr); ok && len(la.Addr) == 6 && !allZero(la.Addr) {
				macs[darwinNeighKey{idx: rm.Index, ip: dst}] = strings.ToLower(net.HardwareAddr(la.Addr).String())
			}
			continue
		}
		// Default route per interface (includes RTF_IFSCOPE scoped default routes).
		if !dst.IsUnspecified() {
			continue
		}
		if len(rm.Addrs) > 2 && rm.Addrs[2] != nil {
			if mask, ok := routeAddrIP(rm.Addrs[2]); ok && !mask.IsUnspecified() {
				continue
			}
		}
		gw, ok := routeAddrIP(rm.Addrs[1])
		if !ok || gw.IsUnspecified() {
			continue
		}
		gwByIdx[rm.Index] = append(gwByIdx[rm.Index], gw)
	}
	return gwByIdx, macs
}

func routeAddrIP(a route.Addr) (netip.Addr, bool) {
	switch v := a.(type) {
	case *route.Inet4Addr:
		return netip.AddrFrom4(v.IP), true
	case *route.Inet6Addr:
		return netip.AddrFrom16(v.IP).Unmap(), true
	default:
		return netip.Addr{}, false
	}
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}
