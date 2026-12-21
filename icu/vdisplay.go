package icu

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
)

const (
	defaultVirtualDisplayWidth  = 1600
	defaultVirtualDisplayHeight = 1000
	defaultVirtualDisplayHz     = 60.0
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
