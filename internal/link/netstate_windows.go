//go:build windows

package link

import (
	"encoding/binary"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iphlpapiDLL            = windows.NewLazySystemDLL("iphlpapi.dll")
	ole32DLL               = windows.NewLazySystemDLL("ole32.dll")
	oleaut32DLL            = windows.NewLazySystemDLL("oleaut32.dll")
	procGetIpNetTable2     = iphlpapiDLL.NewProc("GetIpNetTable2")
	procFreeMibTable       = iphlpapiDLL.NewProc("FreeMibTable")
	procResolveIpNetEntry2 = iphlpapiDLL.NewProc("ResolveIpNetEntry2")
	procCoInitializeEx     = ole32DLL.NewProc("CoInitializeEx")
	procCoUninitialize     = ole32DLL.NewProc("CoUninitialize")
	procCoCreateInstance   = ole32DLL.NewProc("CoCreateInstance")
	procSysFreeString      = oleaut32DLL.NewProc("SysFreeString")
)

const (
	coinitMultithreaded = 0x0
	clsctxAll           = 23
	nlmCatPublic        = 0
	nlmCatPrivate       = 1
	nlmCatDomain        = 2
)

var (
	clsidNetworkListManager = windows.GUID{Data1: 0xdcb00c01, Data2: 0x570f, Data3: 0x4a9b, Data4: [8]byte{0x8d, 0x69, 0x19, 0x9f, 0xdb, 0xa5, 0x72, 0x3b}}
	iidINetworkListManager  = windows.GUID{Data1: 0xdcb00000, Data2: 0x570f, Data3: 0x4a9b, Data4: [8]byte{0x8d, 0x69, 0x19, 0x9f, 0xdb, 0xa5, 0x72, 0x3b}}
)

type mibIPNetRow2 struct {
	address               [28]byte // SOCKADDR_INET
	interfaceIndex        uint32
	interfaceLuid         uint64
	physicalAddress       [32]byte
	physicalAddressLength uint32
	state                 uint32
	flags                 byte
	_                     [3]byte
	reachabilityTime      uint32 // 88 bytes total on 32-bit and 64-bit Windows
}

type winNetCat struct {
	name string
	cat  uint32
}

func readPlatformNets() []netIface {
	size := uint32(15000)
	var buf []byte
	var err error
	for range 3 {
		buf = make([]byte, size)
		err = windows.GetAdaptersAddresses(
			windows.AF_UNSPEC,
			windows.GAA_FLAG_INCLUDE_PREFIX|windows.GAA_FLAG_INCLUDE_GATEWAYS,
			0,
			(*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])),
			&size,
		)
		if err != windows.ERROR_BUFFER_OVERFLOW {
			break
		}
	}
	if err != nil {
		return nil
	}
	cats := winNetworkCategories()
	neighbors := winNeighbors()

	var out []netIface
	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		if aa.OperStatus != windows.IfOperStatusUp || aa.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK {
			continue
		}
		name := windows.UTF16PtrToString(aa.FriendlyName)
		if name == "" {
			name = windows.BytePtrToString(aa.AdapterName)
		}
		adapterGUID := strings.ToLower(strings.Trim(windows.BytePtrToString(aa.AdapterName), "{}"))
		ni := netIface{Name: name}
		if wc, ok := cats[adapterGUID]; ok {
			ni.NetName = wc.name
			ni.AutoTrust = wc.cat == nlmCatPrivate || wc.cat == nlmCatDomain
		}
		if ni.NetName == "" {
			ni.NetName = name
		}
		for ua := aa.FirstUnicastAddress; ua != nil; ua = ua.Next {
			if ip, ok := sockaddrIP(ua.Address.Sockaddr); ok {
				ni.Addrs = append(ni.Addrs, netip.PrefixFrom(ip, int(ua.OnLinkPrefixLength)))
			}
		}
		for ga := aa.FirstGatewayAddress; ga != nil; ga = ga.Next {
			gw, ok := sockaddrIP(ga.Address.Sockaddr)
			if !ok || gw.IsUnspecified() {
				continue
			}
			ni.HasGW = true
			ifIdx := aa.IfIndex
			if !gw.Is4() && aa.Ipv6IfIndex != 0 {
				ifIdx = aa.Ipv6IfIndex
			}
			if mac := neighbors[winNeighKey{idx: ifIdx, ip: gw}]; mac != "" {
				ni.GW = mac
				break
			}
			if mac := winResolveNeighbor(aa.IfIndex, aa.Ipv6IfIndex, gw); mac != "" {
				ni.GW = mac
				break
			}
		}
		out = append(out, ni)
	}
	return out
}

type winNeighKey struct {
	idx uint32
	ip  netip.Addr
}

func sockaddrIP(sa *syscall.RawSockaddrAny) (netip.Addr, bool) {
	if sa == nil {
		return netip.Addr{}, false
	}
	switch sa.Addr.Family {
	case syscall.AF_INET:
		s4 := (*syscall.RawSockaddrInet4)(unsafe.Pointer(sa))
		return netip.AddrFrom4(s4.Addr), true
	case syscall.AF_INET6:
		s6 := (*syscall.RawSockaddrInet6)(unsafe.Pointer(sa))
		return netip.AddrFrom16(s6.Addr).Unmap(), true
	default:
		return netip.Addr{}, false
	}
}

func rawInetIP(raw [28]byte) (netip.Addr, bool) {
	fam := binary.LittleEndian.Uint16(raw[0:2])
	switch fam {
	case syscall.AF_INET:
		var v [4]byte
		copy(v[:], raw[4:8])
		return netip.AddrFrom4(v), true
	case syscall.AF_INET6:
		var v [16]byte
		copy(v[:], raw[8:24])
		return netip.AddrFrom16(v).Unmap(), true
	default:
		return netip.Addr{}, false
	}
}

func winNeighbors() map[winNeighKey]string {
	out := map[winNeighKey]string{}
	var table unsafe.Pointer
	r, _, _ := procGetIpNetTable2.Call(windows.AF_UNSPEC, uintptr(unsafe.Pointer(&table)))
	if r != 0 || table == nil {
		return out
	}
	defer procFreeMibTable.Call(uintptr(table))
	count := *(*uint32)(table)
	// MSVC /Zp8 aligns MIB_IPNET_ROW2 at offset 8 inside MIB_IPNET_TABLE2 on both 386 and amd64/arm64.
	const rowOffset = 8
	rowSize := unsafe.Sizeof(mibIPNetRow2{})
	for i := range count {
		row := (*mibIPNetRow2)(unsafe.Add(table, rowOffset+uintptr(i)*rowSize))
		if row.physicalAddressLength != 6 || allZero(row.physicalAddress[:6]) {
			continue
		}
		if ip, ok := rawInetIP(row.address); ok {
			out[winNeighKey{idx: row.interfaceIndex, ip: ip}] = strings.ToLower(net.HardwareAddr(row.physicalAddress[:6]).String())
		}
	}
	return out
}

func winResolveNeighbor(idx4, idx6 uint32, gw netip.Addr) string {
	var row mibIPNetRow2
	if gw.Is4() {
		binary.LittleEndian.PutUint16(row.address[0:2], syscall.AF_INET)
		b := gw.As4()
		copy(row.address[4:8], b[:])
		row.interfaceIndex = idx4
	} else {
		binary.LittleEndian.PutUint16(row.address[0:2], syscall.AF_INET6)
		b := gw.As16()
		copy(row.address[8:24], b[:])
		row.interfaceIndex = idx6
	}
	r, _, _ := procResolveIpNetEntry2.Call(uintptr(unsafe.Pointer(&row)), 0)
	if r != 0 || row.physicalAddressLength != 6 || allZero(row.physicalAddress[:6]) {
		return ""
	}
	return strings.ToLower(net.HardwareAddr(row.physicalAddress[:6]).String())
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func vtblCall(obj unsafe.Pointer, index uintptr, args ...uintptr) uintptr {
	vtbl := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(vtbl, index*unsafe.Sizeof(uintptr(0))))
	callArgs := make([]uintptr, 0, 1+len(args))
	callArgs = append(callArgs, uintptr(obj))
	callArgs = append(callArgs, args...)
	r, _, _ := syscall.SyscallN(fn, callArgs...)
	return r
}

func comRelease(obj unsafe.Pointer) {
	if obj != nil {
		vtblCall(obj, 2)
	}
}

func guidToID(g windows.GUID) string {
	return strings.ToLower(strings.Trim(g.String(), "{}"))
}

func takeBSTR(p unsafe.Pointer) string {
	if p == nil {
		return ""
	}
	defer procSysFreeString.Call(uintptr(p))
	// BSTR stores its byte length in the uint32 immediately preceding the UTF-16 buffer.
	byteLen := *(*uint32)(unsafe.Add(p, -4))
	chars := unsafe.Slice((*uint16)(p), byteLen/2)
	return syscall.UTF16ToString(chars)
}

// winNetworkCategories queries INetworkListManager (works unprivileged on Windows 10/11).
func winNetworkCategories() map[string]winNetCat {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded)
	if hr == 0 || hr == 1 {
		defer procCoUninitialize.Call()
	}

	var nlm unsafe.Pointer
	hr, _, _ = procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidNetworkListManager)),
		0,
		clsctxAll,
		uintptr(unsafe.Pointer(&iidINetworkListManager)),
		uintptr(unsafe.Pointer(&nlm)),
	)
	if hr != 0 || nlm == nil {
		return nil
	}
	defer comRelease(nlm)

	// INetworkListManager::GetNetworkConnections = slot 9 (IUnknown 3 + IDispatch 4 + GetNetworks 7 + GetNetwork 8).
	var enum unsafe.Pointer
	if hr = vtblCall(nlm, 9, uintptr(unsafe.Pointer(&enum))); hr != 0 || enum == nil {
		return nil
	}
	defer comRelease(enum)

	out := map[string]winNetCat{}
	for {
		// IEnumNetworkConnections::Next = slot 8 (IUnknown 3 + IDispatch 4 + get__NewEnum 7).
		var conn unsafe.Pointer
		var fetched uint32
		if hr = vtblCall(enum, 8, 1, uintptr(unsafe.Pointer(&conn)), uintptr(unsafe.Pointer(&fetched))); hr != 0 || fetched == 0 || conn == nil {
			break
		}
		// INetworkConnection::GetAdapterId = slot 12; GetNetwork = slot 7.
		var adapterID windows.GUID
		if vtblCall(conn, 12, uintptr(unsafe.Pointer(&adapterID))) == 0 {
			var network unsafe.Pointer
			if vtblCall(conn, 7, uintptr(unsafe.Pointer(&network))) == 0 && network != nil {
				// INetwork: GetName = slot 7; GetCategory = slot 18 (after GetConnectivity at 17).
				var bstr unsafe.Pointer
				var cat uint32
				name := ""
				if vtblCall(network, 7, uintptr(unsafe.Pointer(&bstr))) == 0 {
					name = takeBSTR(bstr)
				}
				if vtblCall(network, 18, uintptr(unsafe.Pointer(&cat))) == 0 {
					out[guidToID(adapterID)] = winNetCat{name: name, cat: cat}
				}
				comRelease(network)
			}
		}
		comRelease(conn)
	}
	return out
}
