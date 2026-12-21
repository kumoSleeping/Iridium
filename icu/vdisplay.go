package icu

import (
	"encoding/binary"
	"encoding/json"
	"hash/fnv"
	"math"
	"os"
	"path/filepath"
)

const (
	defaultVirtualDisplayWidth  = 1600
	defaultVirtualDisplayHeight = 1000
	defaultVirtualDisplayHz     = 60.0
	virtualDisplayVendorID      = uint32(0x4952)
	virtualDisplayProductID     = uint32(0x1337)
	virtualDisplaySerialBase    = uint32(0x49520001)
)

// mainDisplayMode captures the host main display's current mode so macOS virtual displays can
// match it when the caller omits explicit dimensions, preventing main-display resolution jumps
// during macOS's initial mirror bring-up.
type mainDisplayMode struct {
	LogicalW    int
	LogicalH    int
	PixelW      int
	PixelH      int
	RefreshRate float64
	SizeMMW     float64
	SizeMMH     float64
}

// virtualDisplaySpec is the resolved descriptor/mode configuration for a macOS CGVirtualDisplay.
type virtualDisplaySpec struct {
	ModeW       int
	ModeH       int
	MaxPixelW   int
	MaxPixelH   int
	HiDPI       bool
	RefreshRate float64
	SizeMMW     float64
	SizeMMH     float64
}

func defaultVDisplaySizeMM(width, height int) (float64, float64) {
	return math.Round(float64(width) * 0.35), math.Round(float64(height) * 0.35)
}

// virtualDisplayProductIDForSpec derives a deterministic 16-bit product ID keyed by the
// virtual display's logical mode and HiDPI backing so switching between default Retina
// matching and explicit custom sizes never collides with a stale mode cached by WindowServer.
func virtualDisplayProductIDForSpec(spec virtualDisplaySpec) uint32 {
	if !spec.HiDPI && spec.ModeW == defaultVirtualDisplayWidth && spec.ModeH == defaultVirtualDisplayHeight &&
		spec.MaxPixelW == defaultVirtualDisplayWidth && spec.MaxPixelH == defaultVirtualDisplayHeight {
		return virtualDisplayProductID
	}
	h := fnv.New32a()
	var buf [17]byte
	binary.LittleEndian.PutUint32(buf[0:4], uint32(spec.ModeW))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(spec.ModeH))
	binary.LittleEndian.PutUint32(buf[8:12], uint32(spec.MaxPixelW))
	binary.LittleEndian.PutUint32(buf[12:16], uint32(spec.MaxPixelH))
	if spec.HiDPI {
		buf[16] = 1
	}
	_, _ = h.Write(buf[:])
	return 0x2000 | (h.Sum32() & 0x0fff)
}

// extendedDisplayOriginX places a virtual display immediately to the right of the
// rightmost existing non-virtual display (always at least mainX+mainW).
func extendedDisplayOriginX(mainX, mainW float64, peers [][2]float64) int32 {
	right := mainX + mainW
	for _, p := range peers {
		if p[1] > 0 && p[0]+p[1] > right {
			right = p[0] + p[1]
		}
	}
	return int32(math.Round(right))
}

// resolveVirtualDisplaySpec resolves a macOS virtual display's mode and physical descriptor.
// When both reqW and reqH are non-positive and main has a valid logical size, it mirrors the
// main display's logical size, HiDPI backing size, refresh rate, and physical size so macOS
// does not change the main display's mode while bringing up a fresh virtual display.
// Explicit dimensions keep the caller-requested size and HiDPI flag unchanged.
func resolveVirtualDisplaySpec(reqW, reqH int, reqHiDPI bool, main mainDisplayMode) virtualDisplaySpec {
	if reqW <= 0 && reqH <= 0 && main.LogicalW > 0 && main.LogicalH > 0 {
		modeW, modeH := main.LogicalW, main.LogicalH
		hiDPI := reqHiDPI || main.PixelW > main.LogicalW || main.PixelH > main.LogicalH
		maxW, maxH := modeW, modeH
		if hiDPI {
			if main.PixelW > main.LogicalW && main.PixelH > main.LogicalH {
				maxW, maxH = main.PixelW, main.PixelH
			} else {
				maxW, maxH = modeW*2, modeH*2
			}
		}
		rr := main.RefreshRate
		if rr <= 0 {
			rr = defaultVirtualDisplayHz
		}
		mmW, mmH := main.SizeMMW, main.SizeMMH
		if mmW <= 0 || mmH <= 0 {
			mmW, mmH = defaultVDisplaySizeMM(modeW, modeH)
		}
		return virtualDisplaySpec{
			ModeW:       modeW,
			ModeH:       modeH,
			MaxPixelW:   maxW,
			MaxPixelH:   maxH,
			HiDPI:       hiDPI,
			RefreshRate: rr,
			SizeMMW:     mmW,
			SizeMMH:     mmH,
		}
	}

	modeW := reqW
	if modeW <= 0 {
		modeW = defaultVirtualDisplayWidth
	}
	modeH := reqH
	if modeH <= 0 {
		modeH = defaultVirtualDisplayHeight
	}
	maxW, maxH := modeW, modeH
	if reqHiDPI {
		maxW, maxH = modeW*2, modeH*2
	}
	mmW, mmH := defaultVDisplaySizeMM(modeW, modeH)
	return virtualDisplaySpec{
		ModeW:       modeW,
		ModeH:       modeH,
		MaxPixelW:   maxW,
		MaxPixelH:   maxH,
		HiDPI:       reqHiDPI,
		RefreshRate: defaultVirtualDisplayHz,
		SizeMMW:     mmW,
		SizeMMH:     mmH,
	}
}

// SavedWindowPos remembers a window's original frame before moving it to the virtual display.
type SavedWindowPos struct {
	WindowID uint32  `json:"window_id"`
	App      string  `json:"app"`
	OriginX  float64 `json:"origin_x"`
	OriginY  float64 `json:"origin_y"`
	LogicalW float64 `json:"logical_w"`
	LogicalH float64 `json:"logical_h"`
}

// VirtualDisplayInfo describes an active ir-cu virtual display or isolated workspace.
type VirtualDisplayInfo struct {
	Active       bool                      `json:"active"`
	Backend      string                    `json:"backend,omitempty"`
	DesktopName  string                    `json:"desktop_name,omitempty"`
	Env          map[string]string         `json:"env,omitempty"`
	PID          int                       `json:"pid,omitempty"`
	DisplayID    uint32                    `json:"display_id,omitempty"`
	DisplayIndex int                       `json:"display_index,omitempty"`
	Display      *Display                  `json:"display,omitempty"`
	SavedWindows map[uint32]SavedWindowPos `json:"saved_windows,omitempty"`
}

func vdisplayMetaPath(sessionDir string) string {
	return filepath.Join(sessionDir, "vdisplay.json")
}

// LoadVirtualDisplayMeta loads persisted virtual display metadata if present.
func LoadVirtualDisplayMeta(sessionDir string) (*VirtualDisplayInfo, error) {
	data, err := os.ReadFile(vdisplayMetaPath(sessionDir))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var info VirtualDisplayInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// SaveVirtualDisplayMeta writes virtual display metadata atomically.
func SaveVirtualDisplayMeta(sessionDir string, info *VirtualDisplayInfo) error {
	if err := os.MkdirAll(sessionDir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	p := vdisplayMetaPath(sessionDir)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
