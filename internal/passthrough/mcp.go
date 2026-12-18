package passthrough

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
)

// Server names the internal stdio tool provider.
const Server = "ir"

// ToolICU is the internal tool name for visual computer use backed by ir-cu.
const ToolICU = "icu"

// ToolSee is the internal tool name for returning local or /@ir/ images to the model.
const ToolSee = "see"

// ToolsFingerprint identifies the MCP/plugin tool contract for driver ToolsHash checks.
func ToolsFingerprint() string {
	b, _ := json.Marshal(tools())
	return Hash(b)
}

// ServerTool maps an internal passthrough server+tool pair back to its tool name.
func ServerTool(server, tool string) (string, bool) {
	if server == Server && isKnownTool(tool) {
		return tool, true
	}
	return "", false
}

// CanonicalTool strips a host-prefixed internal passthrough tool name (mcp__ir__* or mcp_ir_*)
// back to its tool name.
func CanonicalTool(name string) (string, bool) {
	for _, pre := range []string{"mcp__" + Server + "__", "mcp_" + Server + "_"} {
		if tool, ok := strings.CutPrefix(name, pre); ok && isKnownTool(tool) {
			return tool, true
		}
	}
	return "", false
}

// DisplayTool preserves names from other servers and built-in tools.
func DisplayTool(name string) string {
	if n, ok := CanonicalTool(name); ok {
		return n
	}
	return name
}

func isFileOp(tool string) bool {
	return tool == "read" || tool == "edit" || tool == "write"
}

func isMCPTool(tool string) bool {
	return tool == ToolICU || tool == ToolSee
}

// isKnownTool includes historical tools (read/edit/write/ir_code) so older transcripts keep rendering cleanly.
func isKnownTool(tool string) bool {
	return isFileOp(tool) || isMCPTool(tool) || tool == ToolCode
}

type object = map[string]any

func tools() []object {
	icuSpec := object{
		"name":        ToolICU,
		"description": "Visual computer use on macOS, Windows or Linux (X11/VNC/Wayland; Link hosts host@<node> or local host only; Lite Bash is not supported). Pass a cu command or multi-line script; returns text and a compressed screenshot by default. Use windows, shot --window ID and screenshot coordinates. Input goes to the target window alone, even a covered one, never to the person's mouse; never activate an app to work around occlusion. One script runs several steps in one go, e.g. click, then scroll, or down/move/up for a custom drag.",
		"inputSchema": object{
			"type":                 "object",
			"additionalProperties": false,
			"properties": object{
				"script":   object{"type": "string", "description": "cu command or multi-line script (status, windows, shot, zoom, click, hover, drag, down, move, up, scroll, type, key, wait, sleep, display)"},
				"computer": object{"type": "string", "description": "Target host: omit or empty for local host, or host@<linked node>"},
				"image":    object{"type": "boolean", "default": true, "description": "Return screenshot image in the tool result (default true; set false to skip)"},
				"session":  object{"type": "string", "description": "ir-cu session name (default \"default\")"},
				"no_zones": object{"type": "boolean", "description": "flat numeric marks 1..N instead of A-F zones"},
				"force":    object{"type": "boolean", "description": "skip visual drift checks"},
			},
			"required": []string{"script"},
		},
	}
	seeSpec := object{
		"name":        ToolSee,
		"description": "Return 1..8 local or /@ir/ images directly in the tool result (WebP-compressed). Pass crop (x,y,w,h) on a single image to inspect a region.",
		"inputSchema": object{
			"type":                 "object",
			"additionalProperties": false,
			"properties": object{
				"paths": object{
					"type":        "array",
					"items":       object{"type": "string"},
					"minItems":    1,
					"maxItems":    8,
					"description": "Local or /@ir/<place>/<path> image paths (1..8)",
				},
				"crop": object{"type": "string", "description": "Optional pixel rectangle x,y,w,h (only valid when paths has 1 image)"},
			},
			"required": []string{"paths"},
		},
	}
	return []object{icuSpec, seeSpec}
}

type rpcRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		Version string          `json:"protocolVersion"`
		Name    string          `json:"name"`
		Args    json.RawMessage `json:"arguments"`
	} `json:"params"`
}

type MCP struct {
	Only []string
}

// Serve runs a stdio MCP server exposing icu and see.
func (m MCP) Serve(in io.Reader, out io.Writer, run func(Request) (Result, error)) error {
	only := m.Only
	catalog := tools()
	if len(only) != 0 {
		catalog = slices.DeleteFunc(catalog, func(t object) bool { return !slices.Contains(only, t["name"].(string)) })
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(nil, 8<<20)
	send := json.NewEncoder(out)
	for sc.Scan() {
		var req rpcRequest
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			if err := send.Encode(object{"jsonrpc": "2.0", "id": nil, "error": object{"code": -32700, "message": "parse error"}}); err != nil {
				return err
			}
			continue
		}
		if len(req.ID) == 0 {
			continue
		}
		reply := object{"jsonrpc": "2.0", "id": req.ID}
		switch req.Method {
		case "initialize":
			reply["result"] = object{"protocolVersion": req.Params.Version, "capabilities": object{"tools": object{}}, "serverInfo": object{"name": "iridium", "version": "1"}}
		case "ping":
			reply["result"] = object{}
		case "tools/list":
			reply["result"] = object{"tools": catalog}
		case "tools/call":
			res, err := CallTool(req.Params.Name, req.Params.Args, run, only)
			reply["result"] = ToolResponse(res, err)
		default:
			reply["error"] = object{"code": -32601, "message": "method not found"}
		}
		if err := send.Encode(reply); err != nil {
			return err
		}
	}
	return sc.Err()
}

// ToolResponse formats a tool execution result into MCP/plugin content blocks.
func ToolResponse(res Result, err error) object {
	content := res.Content
	if content == nil && err == nil {
		if res.Text != "" || res.Image == "" {
			content = append(content, TextBlock(res.Text))
		}
		if res.Image != "" {
			_, data, _ := strings.Cut(res.Image, ",")
			content = append(content, Block{Type: "image", MIME: res.MIME, Data: data})
		}
	}
	if err != nil {
		content = append(content, TextBlock(err.Error()))
	}
	out := object{"content": content}
	if err != nil {
		out["isError"] = true
	}
	return out
}

type toolArgs struct {
	Computer string   `json:"computer,omitempty"`
	Script   string   `json:"script,omitempty"`
	Image    *bool    `json:"image,omitempty"`
	Session  string   `json:"session,omitempty"`
	NoZones  bool     `json:"no_zones,omitempty"`
	Force    bool     `json:"force,omitempty"`
	Paths    []string `json:"paths,omitempty"`
	Crop     string   `json:"crop,omitempty"`
}

// CallTool validates and dispatches an icu or see tool invocation from MCP or a native plugin.
func CallTool(name string, rawArgs json.RawMessage, run func(Request) (Result, error), only []string) (Result, error) {
	if !isMCPTool(name) || len(only) > 0 && !slices.Contains(only, name) {
		return Result{}, errors.New("unknown tool")
	}
	var a toolArgs
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return Result{}, err
		}
	}
	noImage := a.Image != nil && !*a.Image
	return run(Request{
		Op:       name,
		Computer: a.Computer,
		Script:   a.Script,
		NoImage:  noImage,
		Session:  a.Session,
		NoZones:  a.NoZones,
		Force:    a.Force,
		Paths:    a.Paths,
		Crop:     a.Crop,
	})
}
