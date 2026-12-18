// Package mcp exposes ICU as a standalone stdio Model Context Protocol server
// so any MCP-capable client (Claude Code, Codex, Cursor, etc.) can use it
// directly without running the full Iridium daemon.
package mcp

import (
	"bufio"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/kumoSleeping/iridium/icu"
	icucli "github.com/kumoSleeping/iridium/icu/cli"
)

// ToolName is the MCP tool name exposed by Server.
const ToolName = "icu"

// Server handles JSON-RPC 2.0 MCP requests over stdio for local ICU sessions.
type Server struct {
	Open       func() (icu.Backend, error)
	SessionDir string
	Version    string

	mu       sync.Mutex
	sessions map[string]*sessionState
}

type sessionState struct {
	mu  sync.Mutex
	mem icu.MemorySession
}

type object = map[string]any

type rpcRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		ProtocolVersion string          `json:"protocolVersion"`
		Name            string          `json:"name"`
		Arguments       json.RawMessage `json:"arguments"`
	} `json:"params"`
}

type icuArgs struct {
	Script  string `json:"script"`
	Image   *bool  `json:"image,omitempty"`
	Session string `json:"session,omitempty"`
	NoZones bool   `json:"no_zones,omitempty"`
	Force   bool   `json:"force,omitempty"`
}

// Serve runs the stdio MCP loop until EOF or context cancellation.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(nil, 8<<20)
	enc := json.NewEncoder(out)
	for sc.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var req rpcRequest
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			if werr := enc.Encode(object{"jsonrpc": "2.0", "id": nil, "error": object{"code": -32700, "message": "parse error"}}); werr != nil {
				return werr
			}
			continue
		}
		if len(req.ID) == 0 {
			continue
		}
		reply := object{"jsonrpc": "2.0", "id": req.ID}
		switch req.Method {
		case "initialize":
			reply["result"] = object{
				"protocolVersion": cmp.Or(req.Params.ProtocolVersion, "2024-11-05"),
				"capabilities":    object{"tools": object{}},
				"serverInfo":      object{"name": "icu", "version": cmp.Or(s.Version, icucli.Version)},
			}
		case "ping":
			reply["result"] = object{}
		case "tools/list":
			reply["result"] = object{"tools": []object{toolSpec()}}
		case "tools/call":
			reply["result"] = s.callTool(ctx, req.Params.Name, req.Params.Arguments)
		default:
			reply["error"] = object{"code": -32601, "message": "method not found"}
		}
		if err := enc.Encode(reply); err != nil {
			return err
		}
	}
	return sc.Err()
}

func toolSpec() object {
	return object{
		"name":        ToolName,
		"description": "Visual computer use on macOS, Windows or Linux. Pass a cu command or multi-line script; returns text and a compressed screenshot by default. Use windows, shot --window ID and screenshot coordinates. Input goes to the target window alone, even a covered one, never to the person's mouse.",
		"inputSchema": object{
			"type":                 "object",
			"additionalProperties": false,
			"properties": object{
				"script":   object{"type": "string", "description": "cu command or multi-line script (status, windows, shot, zoom, click, hover, drag, down, move, up, scroll, type, key, wait, sleep, display)"},
				"image":    object{"type": "boolean", "default": true, "description": "Return screenshot image in the tool result (default true; set false to skip)"},
				"session":  object{"type": "string", "description": "session name (default \"default\")"},
				"no_zones": object{"type": "boolean", "description": "flat numeric marks 1..N instead of A-F zones"},
				"force":    object{"type": "boolean", "description": "skip visual drift checks"},
			},
			"required": []string{"script"},
		},
	}
}

func (s *Server) session(name string) *sessionState {
	name = cmp.Or(strings.TrimSpace(name), "default")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		s.sessions = map[string]*sessionState{}
	}
	st, ok := s.sessions[name]
	if !ok {
		st = &sessionState{}
		s.sessions[name] = st
	}
	return st
}

func (s *Server) callTool(ctx context.Context, name string, rawArgs json.RawMessage) object {
	if name != ToolName {
		return errResponse(fmt.Errorf("unknown tool %q", name))
	}
	var args icuArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return errResponse(fmt.Errorf("invalid arguments: %w", err))
	}
	script := strings.TrimSpace(args.Script)
	if script == "" {
		return errResponse(errors.New("icu: script is empty"))
	}
	open := s.Open
	if open == nil {
		open = icu.NewNativeBackend
	}
	st := s.session(args.Session)
	st.mu.Lock()
	defer st.mu.Unlock()

	backend, err := open()
	if err != nil {
		return errResponse(err)
	}
	if closer, ok := backend.(io.Closer); ok {
		defer closer.Close()
	}

	sessName := cmp.Or(strings.TrimSpace(args.Session), "default")
	sessDir := s.SessionDir
	if sessDir == "" {
		sessDir, _ = icu.DefaultSessionDir("", sessName)
	} else {
		sessDir = filepath.Join(sessDir, sessName)
	}
	eng, err := icu.NewEngine(backend, icu.Options{
		Memory:     &st.mem,
		SessionDir: sessDir,
		NoZones:    args.NoZones,
		Force:      args.Force,
	})
	if err != nil {
		return errResponse(err)
	}
	run, err := icucli.RunScript(ctx, eng, strings.NewReader(script), false, false)
	eng.Release()
	if err != nil {
		return errResponse(err)
	}

	text := run.Text()
	var content []object
	if text != "" {
		content = append(content, object{"type": "text", "text": text})
	}
	wantImage := args.Image == nil || *args.Image
	if wantImage {
		frame := eng.Frame()
		img := frame.Marked
		if len(img) == 0 {
			img = frame.Raw
		}
		if len(img) > 0 {
			comp, mime, _, _, cerr := icu.CompressForTurn(img, icu.DefaultMaxWidth, icu.DefaultQuality)
			if cerr == nil {
				content = append(content, object{
					"type":     "image",
					"mimeType": mime,
					"data":     base64.StdEncoding.EncodeToString(comp),
				})
			}
		}
	}
	if len(content) == 0 {
		content = append(content, object{"type": "text", "text": "ok"})
	}
	out := object{"content": content}
	if run.StoppedReason != "" {
		out["isError"] = true
	}
	return out
}

func errResponse(err error) object {
	return object{
		"content": []object{{"type": "text", "text": err.Error()}},
		"isError": true,
	}
}
