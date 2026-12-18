package api

// CUCap describes the native backend of the node serving the request.
// macOS still checks the user's privacy permissions for each operation.
type CUCap struct {
	Supported bool   `json:"supported"`
	OS        string `json:"os"`
}

// CURun runs a script on the local host or host@<linked node>.
// Session names a series of captures and actions by the same caller.
type CURun struct {
	Computer  string `json:"computer,omitempty"`
	Script    string `json:"script"`
	Session   string `json:"session,omitempty"`
	Format    string `json:"format,omitempty"`
	MaxWidth  int    `json:"maxWidth,omitempty"`
	Quality   int    `json:"quality,omitempty"`
	Raw       bool   `json:"raw,omitempty"`
	NoZones   bool   `json:"noZones,omitempty"`
	NoOverlay bool   `json:"noOverlay,omitempty"`
	Force     bool   `json:"force,omitempty"`
}

// CUResult includes the last frame even if an action was intercepted.
// Changed is absent if no action compared two frames.
type CUResult struct {
	OK           bool     `json:"ok"`
	Text         string   `json:"text"`
	RawBase64    string   `json:"rawBase64,omitempty"`
	MarkedBase64 string   `json:"markedBase64,omitempty"`
	MIME         string   `json:"mime,omitempty"`
	OutW         int      `json:"outW,omitempty"`
	OutH         int      `json:"outH,omitempty"`
	Marks        []CUMark `json:"marks,omitempty"`
	Changed      *bool    `json:"changed,omitempty"`
	Error        string   `json:"error,omitempty"`
}

// CUMark coordinates are pixels of the returned image.
type CUMark struct {
	ID     int     `json:"id"`
	Label  string  `json:"label"`
	Zone   string  `json:"zone,omitempty"`
	Box    CUBox   `json:"box"`
	Center CUPoint `json:"center"`
}

type CUPoint struct {
	X int `json:"x"`
	Y int `json:"y"`
}

type CUBox struct {
	X1 int `json:"x1"`
	Y1 int `json:"y1"`
	X2 int `json:"x2"`
	Y2 int `json:"y2"`
}

// InjectedImage is one compressed image injected into the caller's running turn (used by agy MCP tools).
type InjectedImage struct {
	MIME string `json:"mimeType"`
	Data string `json:"data"`
}

// InjectImages steers images into the calling hosted session's active turn.
type InjectImages struct {
	Tag    string          `json:"tag,omitempty"`
	Text   string          `json:"text,omitempty"`
	Images []InjectedImage `json:"images"`
}

// InjectImagesResult reports whether the running turn accepted the injected images.
type InjectImagesResult struct {
	OK       bool `json:"ok"`
	Injected bool `json:"injected"`
}
