//go:build windows

package icu

import (
	"fmt"
	"image"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	combase = windows.NewLazySystemDLL("combase.dll")
	d3d11   = windows.NewLazySystemDLL("d3d11.dll")

	procRoInitialize           = combase.NewProc("RoInitialize")
	procRoUninitialize         = combase.NewProc("RoUninitialize")
	procRoGetActivationFactory = combase.NewProc("RoGetActivationFactory")
	procWinCreateString        = combase.NewProc("WindowsCreateString")
	procWinDeleteString        = combase.NewProc("WindowsDeleteString")

	procD3D11CreateDevice                    = d3d11.NewProc("D3D11CreateDevice")
	procCreateDirect3D11DeviceFromDXGIDevice = d3d11.NewProc("CreateDirect3D11DeviceFromDXGIDevice")
)

var (
	// IGraphicsCaptureItemInterop {3628e81b-3cac-4c60-b7f4-23ce0e0c3356}
	iidGraphicsCaptureItemInterop = windows.GUID{Data1: 0x3628e81b, Data2: 0x3cac, Data3: 0x4c60, Data4: [8]byte{0xb7, 0xf4, 0x23, 0xce, 0x0e, 0x0c, 0x33, 0x56}}
	// IGraphicsCaptureItem {79c3f95b-31f7-4ec2-a464-632ef5d30760}
	iidGraphicsCaptureItem = windows.GUID{Data1: 0x79c3f95b, Data2: 0x31f7, Data3: 0x4ec2, Data4: [8]byte{0xa4, 0x64, 0x63, 0x2e, 0xf5, 0xd3, 0x07, 0x60}}
	// IDirect3D11CaptureFramePoolStatics2 {589b103f-6bbc-5df5-a991-02e28b3b66d5}
	iidCaptureFramePoolStatics2 = windows.GUID{Data1: 0x589b103f, Data2: 0x6bbc, Data3: 0x5df5, Data4: [8]byte{0xa9, 0x91, 0x02, 0xe2, 0x8b, 0x3b, 0x66, 0xd5}}
	// IDirect3DDxgiInterfaceAccess {a9b3d012-3df2-4ee3-b8d1-8695ef457a3c}
	iidDXGIInterfaceAccess = windows.GUID{Data1: 0xa9b3d012, Data2: 0x3df2, Data3: 0x4ee3, Data4: [8]byte{0xb8, 0xd1, 0x86, 0x95, 0xef, 0x45, 0x7a, 0x3c}}
	// IDXGIDevice {54ec77fa-1377-44e6-8c32-88fd5f44c84c}
	iidDXGIDevice = windows.GUID{Data1: 0x54ec77fa, Data2: 0x1377, Data3: 0x44e6, Data4: [8]byte{0x8c, 0x32, 0x88, 0xfd, 0x5f, 0x44, 0xc8, 0x4c}}
	// ID3D11Texture2D {6f15aaf2-d208-4e89-9ab4-489535d34f9c}
	iidD3D11Texture2D = windows.GUID{Data1: 0x6f15aaf2, Data2: 0xd208, Data3: 0x4e89, Data4: [8]byte{0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}}
	// IClosable {30d5a829-7fa4-4026-83bb-d75bae4ea99e}
	iidClosable = windows.GUID{Data1: 0x30d5a829, Data2: 0x7fa4, Data3: 0x4026, Data4: [8]byte{0x83, 0xbb, 0xd7, 0x5b, 0xae, 0x4e, 0xa9, 0x9e}}
)

const (
	roInitMultithreaded = 1

	d3dDriverTypeHardware   = 1
	d3dCreateDeviceBGRA     = 0x20
	dxgiFormatB8G8R8A8Unorm = 87
	d3d11UsageStaging       = 3
	d3d11CPUAccessRead      = 0x20000
	d3d11MapRead            = 1

	// Verified COM/WinRT vtable slots.
	slotQueryInterface              = 0
	slotRelease                     = 2
	slotInteropCreateForWindow      = 3
	slotCaptureItemGetSize          = 7
	slotFramePoolCreateFreeThreaded = 6
	slotFramePoolTryGetNextFrame    = 7
	slotFramePoolCreateSession      = 10
	slotCaptureSessionStart         = 6
	slotCaptureFrameGetSurface      = 6
	slotDXGIAccessGetInterface      = 3
	slotClosableClose               = 6
	slotD3D11DeviceCreateTexture2D  = 5
	slotD3D11DeviceGetImmContext    = 40
	slotD3D11Tex2DGetDesc           = 10
	slotD3D11CtxMap                 = 14
	slotD3D11CtxUnmap               = 15
	slotD3D11CtxCopyResource        = 47
)

type wgcSizeInt32 struct {
	W, H int32
}

type d3d11Texture2DDesc struct {
	Width, Height     uint32
	MipLevels         uint32
	ArraySize         uint32
	Format            uint32
	SampleCount       uint32
	SampleQuality     uint32
	Usage             uint32
	BindFlags         uint32
	CPUAccessFlags    uint32
	MiscFlags         uint32
}

type d3d11MappedSubresource struct {
	Data       unsafe.Pointer
	RowPitch   uint32
	DepthPitch uint32
}

func closeAndRelease(o uiaObj) {
	if o == nil {
		return
	}
	var closable uiaObj
	if callUIA(o, slotQueryInterface, uintptr(unsafe.Pointer(&iidClosable)), uintptr(unsafe.Pointer(&closable))) == 0 && closable != nil {
		callUIA(closable, slotClosableClose)
		releaseUIA(closable)
	}
	releaseUIA(o)
}

func makeHString(s string) (uintptr, error) {
	u := utf16.Encode([]rune(s))
	if len(u) == 0 {
		return 0, nil
	}
	var hs uintptr
	hr, _, _ := procWinCreateString.Call(uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&hs)))
	if hr != 0 {
		return 0, fmt.Errorf("WindowsCreateString: %#x", hr)
	}
	return hs, nil
}

// captureWindowWGC captures a non-minimized window via Windows.Graphics.Capture
// (DWM composition frame), handling occluded GPU/Chromium/DirectX windows cleanly.
// Callers fall back to PrintWindow when WGC is unavailable or returns an error.
func captureWindowWGC(h windows.HWND) (*image.RGBA, error) {
	if procRoGetActivationFactory.Find() != nil || procCreateDirect3D11DeviceFromDXGIDevice.Find() != nil {
		return nil, fmt.Errorf("WGC unavailable on this Windows build")
	}
	if hr, _, _ := procRoInitialize.Call(roInitMultithreaded); hr == 0 || hr == 1 {
		defer procRoUninitialize.Call()
	}

	// 1. Create D3D11 device + WinRT IDirect3DDevice wrapper.
	var dev, ctx uiaObj
	hr, _, _ := procD3D11CreateDevice.Call(0, d3dDriverTypeHardware, 0, d3dCreateDeviceBGRA, 0, 0, 7 /* D3D11_SDK_VERSION */, uintptr(unsafe.Pointer(&dev)), 0, uintptr(unsafe.Pointer(&ctx)))
	if hr != 0 || dev == nil || ctx == nil {
		releaseUIA(ctx)
		releaseUIA(dev)
		return nil, fmt.Errorf("D3D11CreateDevice: %#x", hr)
	}
	defer releaseUIA(dev)
	defer releaseUIA(ctx)

	var dxgiDev uiaObj
	if callUIA(dev, slotQueryInterface, uintptr(unsafe.Pointer(&iidDXGIDevice)), uintptr(unsafe.Pointer(&dxgiDev))) != 0 || dxgiDev == nil {
		return nil, fmt.Errorf("QueryInterface(IDXGIDevice) failed")
	}
	defer releaseUIA(dxgiDev)

	var rtDev uiaObj
	hr, _, _ = procCreateDirect3D11DeviceFromDXGIDevice.Call(uintptr(unsafe.Pointer(dxgiDev)), uintptr(unsafe.Pointer(&rtDev)))
	if hr != 0 || rtDev == nil {
		return nil, fmt.Errorf("CreateDirect3D11DeviceFromDXGIDevice: %#x", hr)
	}
	defer releaseUIA(rtDev)

	// 2. Create GraphicsCaptureItem for HWND.
	itemName, err := makeHString("Windows.Graphics.Capture.GraphicsCaptureItem")
	if err != nil {
		return nil, err
	}
	defer procWinDeleteString.Call(itemName)

	var interop uiaObj
	hr, _, _ = procRoGetActivationFactory.Call(itemName, uintptr(unsafe.Pointer(&iidGraphicsCaptureItemInterop)), uintptr(unsafe.Pointer(&interop)))
	if hr != 0 || interop == nil {
		return nil, fmt.Errorf("RoGetActivationFactory(GraphicsCaptureItem): %#x", hr)
	}
	defer releaseUIA(interop)

	var item uiaObj
	if callUIA(interop, slotInteropCreateForWindow, uintptr(h), uintptr(unsafe.Pointer(&iidGraphicsCaptureItem)), uintptr(unsafe.Pointer(&item))) != 0 || item == nil {
		return nil, fmt.Errorf("CreateForWindow failed")
	}
	defer releaseUIA(item)

	var sz wgcSizeInt32
	if callUIA(item, slotCaptureItemGetSize, uintptr(unsafe.Pointer(&sz))) != 0 || sz.W < 1 || sz.H < 1 || int64(sz.W)*int64(sz.H) > 64<<20 {
		return nil, fmt.Errorf("invalid WGC item size %dx%d", sz.W, sz.H)
	}

	// 3. Create free-threaded frame pool and start capture session.
	poolName, err := makeHString("Windows.Graphics.Capture.Direct3D11CaptureFramePool")
	if err != nil {
		return nil, err
	}
	defer procWinDeleteString.Call(poolName)

	var poolStatics uiaObj
	hr, _, _ = procRoGetActivationFactory.Call(poolName, uintptr(unsafe.Pointer(&iidCaptureFramePoolStatics2)), uintptr(unsafe.Pointer(&poolStatics)))
	if hr != 0 || poolStatics == nil {
		return nil, fmt.Errorf("RoGetActivationFactory(FramePoolStatics2): %#x", hr)
	}
	defer releaseUIA(poolStatics)

	var pool uiaObj
	packedSize := uintptr(uint32(sz.W)) | uintptr(uint32(sz.H))<<32
	if callUIA(poolStatics, slotFramePoolCreateFreeThreaded, uintptr(unsafe.Pointer(rtDev)), dxgiFormatB8G8R8A8Unorm, 1, packedSize, uintptr(unsafe.Pointer(&pool))) != 0 || pool == nil {
		return nil, fmt.Errorf("CreateFreeThreaded failed")
	}
	defer closeAndRelease(pool)

	var sess uiaObj
	if callUIA(pool, slotFramePoolCreateSession, uintptr(unsafe.Pointer(item)), uintptr(unsafe.Pointer(&sess))) != 0 || sess == nil {
		return nil, fmt.Errorf("CreateCaptureSession failed")
	}
	defer closeAndRelease(sess)

	if callUIA(sess, slotCaptureSessionStart) != 0 {
		return nil, fmt.Errorf("StartCapture failed")
	}

	// 4. Poll briefly for the first composed frame.
	var frame uiaObj
	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if callUIA(pool, slotFramePoolTryGetNextFrame, uintptr(unsafe.Pointer(&frame))) == 0 && frame != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if frame == nil {
		return nil, fmt.Errorf("WGC timed out waiting for frame")
	}
	defer closeAndRelease(frame)

	// 5. Extract ID3D11Texture2D, copy to CPU staging texture, and convert BGRA -> RGBA.
	var surf uiaObj
	if callUIA(frame, slotCaptureFrameGetSurface, uintptr(unsafe.Pointer(&surf))) != 0 || surf == nil {
		return nil, fmt.Errorf("frame.Surface failed")
	}
	defer releaseUIA(surf)

	var access uiaObj
	if callUIA(surf, slotQueryInterface, uintptr(unsafe.Pointer(&iidDXGIInterfaceAccess)), uintptr(unsafe.Pointer(&access))) != 0 || access == nil {
		return nil, fmt.Errorf("QueryInterface(IDirect3DDxgiInterfaceAccess) failed")
	}
	defer releaseUIA(access)

	var srcTex uiaObj
	if callUIA(access, slotDXGIAccessGetInterface, uintptr(unsafe.Pointer(&iidD3D11Texture2D)), uintptr(unsafe.Pointer(&srcTex))) != 0 || srcTex == nil {
		return nil, fmt.Errorf("GetInterface(ID3D11Texture2D) failed")
	}
	defer releaseUIA(srcTex)

	var desc d3d11Texture2DDesc
	callUIA(srcTex, slotD3D11Tex2DGetDesc, uintptr(unsafe.Pointer(&desc)))
	if desc.Width == 0 || desc.Height == 0 || uint64(desc.Width)*uint64(desc.Height) > 64<<20 {
		return nil, fmt.Errorf("invalid WGC texture size %dx%d", desc.Width, desc.Height)
	}

	stagingDesc := desc
	stagingDesc.Usage = d3d11UsageStaging
	stagingDesc.BindFlags = 0
	stagingDesc.CPUAccessFlags = d3d11CPUAccessRead
	stagingDesc.MiscFlags = 0

	var staging uiaObj
	if callUIA(dev, slotD3D11DeviceCreateTexture2D, uintptr(unsafe.Pointer(&stagingDesc)), 0, uintptr(unsafe.Pointer(&staging))) != 0 || staging == nil {
		return nil, fmt.Errorf("CreateTexture2D(staging) failed")
	}
	defer releaseUIA(staging)

	callUIA(ctx, slotD3D11CtxCopyResource, uintptr(unsafe.Pointer(staging)), uintptr(unsafe.Pointer(srcTex)))

	var mapped d3d11MappedSubresource
	if callUIA(ctx, slotD3D11CtxMap, uintptr(unsafe.Pointer(staging)), 0, d3d11MapRead, 0, uintptr(unsafe.Pointer(&mapped))) != 0 || mapped.Data == nil {
		return nil, fmt.Errorf("ID3D11DeviceContext::Map failed")
	}
	defer callUIA(ctx, slotD3D11CtxUnmap, uintptr(unsafe.Pointer(staging)), 0)

	w, ht := int(desc.Width), int(desc.Height)
	pitch := int(mapped.RowPitch)
	if pitch < w*4 {
		return nil, fmt.Errorf("unexpected row pitch %d for width %d", pitch, w)
	}
	raw := unsafe.Slice((*byte)(mapped.Data), pitch*ht)
	img := image.NewRGBA(image.Rect(0, 0, w, ht))
	for y := 0; y < ht; y++ {
		srcRow := raw[y*pitch : y*pitch+w*4]
		dstRow := img.Pix[y*img.Stride : y*img.Stride+w*4]
		for x := 0; x < w*4; x += 4 {
			dstRow[x] = srcRow[x+2]
			dstRow[x+1] = srcRow[x+1]
			dstRow[x+2] = srcRow[x]
			dstRow[x+3] = 255
		}
	}
	return img, nil
}

// Keep syscall referenced on all Windows builds even if helper changes.
var _ = syscall.SyscallN
