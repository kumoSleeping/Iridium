package icu

import (
	"encoding/json"
	"os"
	"path/filepath"
)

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
