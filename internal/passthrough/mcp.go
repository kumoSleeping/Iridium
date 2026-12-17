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

// ToolICU is the MCP tool name for visual computer use backed by computer-side ir-cu.
const ToolICU = "icu"

// ToolsFingerprint identifies the MCP tool contract exposed by Serve for driver ToolsHash checks.
func ToolsFingerprint() string {
	b, _ := json.Marshal([][]object{tools(false), tools(true)})
	return Hash(b)
}

// ServerTool maps an internal passthrough server+tool pair back to its tool name.
func ServerTool(server, tool string) (string, bool) {
	if server == Server && isMCPTool(tool) {
		return tool, true
	}
	return "", false
}

// CanonicalTool strips a host-prefixed internal passthrough tool name (mcp__ir__* or mcp_ir_*)
// back to its tool name.
func CanonicalTool(name string) (string, bool) {
	for _, pre := range []string{"mcp__" + Server + "__", "mcp_" + Server + "_"} {
		if tool, ok := strings.CutPrefix(name, pre); ok && isMCPTool(tool) {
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
	return isFileOp(tool) || tool == ToolICU || tool == ToolCode
}

type object = map[string]any

func tools(workspace bool) []object {
	path := "/@ir/host@<node>/<path> or /@ir/<name>@<node>/<path>"
	read := "Read a remote text or image file."
	edit := "Replace exact text in a remote file read earlier."
	write := "Create or overwrite a remote file. Read existing files first."
	if workspace {
		path = "Local path or " + path
		read = "Read text or an image."
		edit = "Replace exact text, including after shell writes. Only remote files need a prior read."
		write = "Create or replace a file. Only existing remote files need a prior read."
	}
	field := func(kind string) object { return object{"type": kind} }
	fileSpec := func(name, description string, props object, required ...string) object {
		props["file_path"] = object{"type": "string", "description": path}
		return object{"name": name, "description": description, "inputSchema": object{
			"type": "object", "additionalProperties": false, "properties": props, "required": append([]string{"file_path"}, required...),
		}}
	}
	icuSpec := object{
		"name": ToolICU,
		"description": "Visual computer use ONLY on Link hosts (host@<node>) or a supported local host; Lite Bash connections are NOT supported. " +
			"Proxy mode (optional, for multi-step UI tasks): pass goal + accept + stop (optional window, inputs, max_steps, engine) to delegate execution to Iridium's globally configured low-cost proxy model (default qwen/qwen4-35b-a3b; optional Jev; details: ir help icu proxy). " +
			"Direct mode: pass script (one cu command or multi-line script; zones A-F; zoom A..F only when dense). Never steal foreground with activate when occluded; use display up + display move.",
		"inputSchema": object{
			"type":                 "object",
			"additionalProperties": false,
			"properties": object{
				"computer":  object{"type": "string", "description": "Target host: empty for local host, or host@<linked node>"},
				"script":    object{"type": "string", "description": "Direct mode: cu command or multi-line script (status, windows, shot, zoom, click, hover, drag, scroll, type, key, wait, sleep, display)"},
				"session":   object{"type": "string", "description": "Direct mode: ir-cu session name (default \"default\")"},
				"no_zones":  object{"type": "boolean", "description": "Direct mode: flat numeric marks 1..N instead of A-F zones"},
				"force":     object{"type": "boolean", "description": "Direct mode: bypass cross-app / mouse-takeover guard"},
				"goal":      object{"type": "string", "description": "Proxy mode: natural-language task goal for the proxy model"},
				"accept":    object{"type": "string", "description": "Proxy mode: acceptance boundary to stop and return success"},
				"stop":      object{"type": "string", "description": "Proxy mode: emergency-stop boundary to abort immediately"},
				"window":    object{"type": "string", "description": "Proxy mode: window app/title/ID to focus and capture"},
				"inputs":    object{"type": "object", "additionalProperties": object{"type": "string"}, "description": "Proxy mode: preset text slots (key -> string)"},
				"max_steps": object{"type": "integer", "description": "Proxy mode: max steps (default 12, cap 30)"},
				"engine":    object{"type": "string", "description": "Proxy mode: engine override (\"vlm\" or \"jev\")"},
			},
			"required": []string{"computer"},
		},
	}
	return []object{
		fileSpec("read",
			read+" Optional 1-based line offset and line limit.",
			object{"offset": field("integer"), "limit": field("integer")}),
		fileSpec("edit",
			edit+" old_string must be unique unless replace_all is true.",
			object{"old_string": field("string"), "new_string": field("string"), "replace_all": field("boolean")}, "old_string", "new_string"),
		fileSpec("write",
			write+" Creates parent directories.",
			object{"content": field("string")}, "content"),
		icuSpec, codeSpec(),
	}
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
	Workspace bool
	Only      []string
}

// Serve runs a stdio MCP server. A driver with native file hooks requests
// a subset. Enforce the same allowlist on discovery and dispatch.
func (m MCP) Serve(in io.Reader, out io.Writer, run func(Request) (Result, error)) error {
	only := m.Only
	catalog := tools(m.Workspace)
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
			res, err := call(req, run, only)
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
	return object{"content": content, "isError": err != nil}
}

type mcpArgs struct {
	CodeArgs
	FilePath string  `json:"file_path"`
	Content  *string `json:"content,omitempty"`
	Old      string  `json:"old_string,omitempty"`
	New      *string `json:"new_string,omitempty"`
	All      bool    `json:"replace_all,omitempty"`
	Offset   int     `json:"offset,omitempty"`
	Limit    int     `json:"limit,omitempty"`
	Computer string            `json:"computer,omitempty"`
	Script   string            `json:"script,omitempty"`
	Session  string            `json:"session,omitempty"`
	NoZones  bool              `json:"no_zones,omitempty"`
	Force    bool              `json:"force,omitempty"`
	Window   string            `json:"window,omitempty"`
	Goal     string            `json:"goal,omitempty"`
	Accept   string            `json:"accept,omitempty"`
	Stop     string            `json:"stop,omitempty"`
	Inputs   map[string]string `json:"inputs,omitempty"`
	MaxSteps int               `json:"max_steps,omitempty"`
	Engine   string            `json:"engine,omitempty"`
}

func call(req rpcRequest, run func(Request) (Result, error), only []string) (Result, error) {
	if !isMCPTool(req.Params.Name) || len(only) > 0 && !slices.Contains(only, req.Params.Name) {
		return Result{}, errors.New("unknown tool")
	}
	var a mcpArgs
	if err := json.Unmarshal(req.Params.Args, &a); err != nil {
		return Result{}, err
	}
	return run(Request{
		CodeArgs: a.CodeArgs,
		Op:       req.Params.Name,
		Path:     a.FilePath,
		Text:     a.Content,
		Old:      a.Old,
		New:      a.New,
		All:      a.All,
		Offset:   a.Offset,
		Limit:    a.Limit,
		Computer: a.Computer,
		Script:   a.Script,
		Session:  a.Session,
		NoZones:  a.NoZones,
		Force:    a.Force,
		Window:   a.Window,
		Goal:     a.Goal,
		Accept:   a.Accept,
		Stop:     a.Stop,
		Inputs:   a.Inputs,
		MaxSteps: a.MaxSteps,
		Engine:   a.Engine,
	})
}
