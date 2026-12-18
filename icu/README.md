# ICU — Standalone Pure-Go Visual Computer Use

`github.com/kumoSleeping/iridium/icu` is a self-contained, pure-Go (zero cgo) visual computer-use engine for **macOS, Windows, and Linux (X11 & Wayland)** that drives target windows in the background **without touching the user's mouse, keyboard, or active foreground window**.

It has zero dependencies on Iridium's `internal/` packages (enforced by `TestModuleIsolation`) and can be used directly as a Go library, a standalone CLI, or a stdio MCP server.

## Install Standalone CLI & MCP Server

```bash
go install github.com/kumoSleeping/iridium/cmd/icu@latest
```

### CLI Quick Start

```bash
icu windows
icu shot --window "Chrome"
icu click E12
icu type "hello"
icu key mod+l
icu display up
```

### MCP Client Configuration (Claude Code / Codex / Cursor / etc.)

```json
{
  "mcpServers": {
    "icu": {
      "command": "icu",
      "args": ["mcp"]
    }
  }
}
```

## Use as a Go Library

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/kumoSleeping/iridium/icu"
)

func main() {
	backend, err := icu.NewNativeBackend()
	if err != nil {
		log.Fatal(err)
	}
	eng, err := icu.NewEngine(backend, icu.Options{})
	if err != nil {
		log.Fatal(err)
	}
	defer eng.Release()

	res, err := eng.ShotWindow(context.Background(), "Chrome")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("captured %dx%d (%d marks)\n", res.Out.W, res.Out.H, res.MarksCount)
}
```

## Packages

- `icu`: Core engine, coordinate/mark target resolver, gesture runner, optional CDP bridge, and native macOS / Windows / Linux backends.
- `icu/uimark`: Pure-Go visual landmark detector and 6-zone overlay renderer (zero external ML/OCR models).
- `icu/cli`: CLI argument parser and multi-step script runner (`icu run -`).
- `icu/mcp`: Standalone stdio Model Context Protocol server exposing the `icu` tool.
- `cmd/icu`: Thin standalone binary wrapping `icu/cli` and `icu/mcp`.

## Platform Channels

| Platform | Capture | Semantic Accessibility | Background Pointer / Keyboard | Isolation (`display up`) |
|---|---|---|---|---|
| **macOS** | `screencapture -l` (ScreenCaptureKit) / optional CDP | `AXPress`, `AXShowMenu`, `AXScrollToVisible`, `AXSelectedText`/`AXValue` | `CGEventPostToPid` + AppKit `subtype 1/2` (no raise) | `CGVirtualDisplay` + PiP |
| **Windows** | **WGC** (`Windows.Graphics.Capture`) → `PrintWindow` / optional CDP | **Native UIA3** (`Invoke`, `Toggle`, `Select`, `Expand`, `Value`, `Scroll`) → MSAA | `PostMessageW` (clear UAC/UIPI errors) | Win32 `CreateDesktopW` (`LaunchOnIsolatedDesktop`) |
| **Linux** | X11 `XComposite` + XRandR / Wayland `grim` / optional CDP | **AT-SPI2** over D-Bus (`DoAction`, `EditableText`, X11 + Wayland) | X11 rootless **MPX + XTEST** (unoccluded) / `XSendEvent` (occluded); Wayland `ext-transient-seat-v1` + Hyprland `sendshortcut` | `gamescope` / `labwc` / `weston` / `Xvfb` / `xpra` |

Optional Chromium/Electron CDP auto-attach works strictly on loopback when the target process runs with `--remote-debugging-port=<N>` or when `ICU_CDP_PORT` / `ICU_CDP_URL` is explicitly set.

See [docs/cu.md](../docs/cu.md) for full architecture notes and explicit non-goals.
