// Package cli runs local computer-use commands and scripts for the CLI and server.
package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	cu "github.com/kumoSleeping/iridium/icu"
)

// Version is printed by `icu version` and `ir cu version`. Callers may override it.
var Version = "dev"

const usage = `ir cu - lightweight vision computer-use CLI (pure Go, zero model)

Rule: Click directly whenever the target is already clear on the overview - do not zoom and waste turns or time.

Usage:
  ir cu [global flags] <command> [args...]

Core Workflow (6 Color Zones):
  - 'shot' divides the screen/window into 6 color-coded zones (3x2):
      Top row:    A (cyan)   | B (green) | C (orange)
      Bottom row: D (violet) | E (gold)  | F (rose)
  - Each zone gets its own prefix (A1..An, ..., F1..Fn) with no artificial cap by default. If your target is visible, click it directly (e.g. 'ir cu click E12').
  - Only when a dense area has tiny/unlabeled controls, run 'ir cu zoom E' (crops zone E at 1:1 with 8% edge overlap and dense E1..En labels), then click.
  - Pass --no-zones if you prefer flat numeric labels (1..N) without zone divisions.
  - 'shot --window <app>' captures one window cleanly and lets you click directly in place.

Commands:
  status                                  Check permissions, displays, session pointer and encoder
  windows [--all]                         Include offscreen windows with --all; select by ID
  shot [--display 0|--vdisplay|--window <id|app>]
                                          Capture screen, virtual display (macOS), or window & mark
  zoom <A..F|target> [--size 640]         1:1 hi-res crop of a zone (8% overlap) or target
  click <target> [--right|--middle|--double] [--mods cmd+shift] [--hold <s>]
  hover <target>
  drag <from> [<via>...] <to> [--right|--middle] [--mods ..] [--hold <s>]
  down <target> [--right|--middle] [--mods ..] [--hold <s>]   Press and keep the button down (script)
  move <target> [--hold <s>]              Drag the button that is down there and stay (hover if none)
  up [target]                             Release it, at target when given
  scroll [target] <dy> | [target] --dy <ticks> [--dx <ticks>]
  pinch [target] --delta <steps>
  type <text> [--paste]
  key <combo>
  resolve <target>                        Show resolved coordinates without acting
  run <script.txt|-> [--stop-on-no-change] [--save-all]
                                          Execute a multi-step script in one session (stops on intercept/error)
  record start | stop                     Film the window last shot, with the pointer (script; 10 min at most):
                                          stop gives a WebM video and when each command began
  display up [--no-pip] [--hidpi] | status | move <app> | pull <app> | down
                                          Opt-in isolated virtual display + PiP monitor (macOS only)
  version                                 Print version

Clicking, Scrolling & Input Guide:
  - Input goes to the target window alone, in the background; the person's mouse, keyboard and
    front app stay as they are. A virtual pointer glides to each target. A plain left click
    presses the control there through the accessibility tree when the window has one, else it
    sends mouse events to the window; method in the reply names the way taken.
  - Judge an action by the picture. changed=false: no difference was measured, which a small
    change (one digit away from the click) also gives. covered=true: other windows hide the
    window whole, and some apps stop drawing then. onscreen=false: it is on another Space,
    minimized or hidden.
  - Clicks:
      ir cu click E12                     Left-click center of E12
      ir cu click E12 --double            Double-click (open file / select word)
      ir cu click E12 --right             Right-click (context menu)
      ir cu click E12 --mods cmd          Cmd-click (shift, ctrl, alt, cmd, mod; join with +)
      ir cu click E12 --hold 1            Long press: the button stays down 1 s
      ir cu click E12-E13                 Click midpoint between E12 and E13 (or E12-E13:0.3)
      ir cu click E12:top-right           Click corner/edge anchor inside E12
      ir cu click E12+24,-6               Click pixel offset (dx,dy) from E12 center
  - Hover:
      ir cu hover E12                     Tooltip or hover menu without clicking; on macOS an app
                                          in the background mostly shows neither
  - Drags and multi-step gestures (one script runs in one go; a button still down at its end is released):
      ir cu drag E3 B7                    Press at E3, drag to B7, release
      ir cu drag A2 C4 F9 --hold 0.5      Press at A2, hold 0.5 s, pass C4, release at F9
      ir cu drag @200,300 @600,300 --mods alt
      down E3 / move C4 --hold 2 / move F9 / up             Step by step, as script lines
  - Scrolling (negative = scroll down, positive = scroll up):
      ir cu scroll E -5                   Scroll down 5 ticks at center of zone E
      ir cu scroll E 8                    Scroll up 8 ticks at center of zone E
      ir cu scroll %650,500 --dy -6       Scroll specific pane (use zone letter or %x,y, not drifting marks)
      ir cu scroll E --dx -4              Horizontal scroll
      ir cu key pgdn / ir cu key pgup     Fast full-page jump after focusing a pane
  - Typing & Shortcuts:
      ir cu click E5 && ir cu type "hello"  Focus field then type (--paste replaces the X11 clipboard)
      ir cu key mod+l / mod+a / enter / esc (mod = cmd on macOS, ctrl on Windows/Linux)
  - No waiting: every action returns once the window has come to rest, a page once it is there.
    settled: at rest. no_change: nothing answered. still_moving: something there never rests.
    still_loading: the page is not there yet; shot goes on to it.
  - Auto-Safety & Drift Tracking:
      Clicks on marks track small visual shifts. Take a fresh screenshot after a window change.
      In a script a mark means the one in the picture last returned (or of a shot or zoom in the
      script), followed to where it is now; if it is gone, the script stops with a new picture.
  - Linux: X11 (VNC too) and Wayland.
  - Virtual display (macOS), when a screen of its own is asked for:
      ir cu display up && ir cu display move <app>
      The person's screen redraws once as it is made. Without it a window is used where it is.

Targets:
  E12 | #E12 | 12     Center of mark E12 (or numeric mark #12)
  A..F                Center of zone A..F (handy for 'scroll E -5' or 'zoom E')
  E12:top-right       Anchor inside mark (center, top, bottom, left, right, top-left, ...)
  E12-E13[:0.3]       Between two marks (default ratio 0.5)
  E12+20,-5           Offset (dx, dy) in output pixels from mark center
  640,480 | @640,480  Pixel of the output image
  @640,360            Direct output-image pixel coordinate
  %500,500            Normalized 0..1000 coordinate
  here                Session pointer (set by a previous pointer action)

Global flags:
  --session <name>    Session name (default "default")
  --dir <path>        State directory (default: ir-cu in the user cache)
  --format <fmt>      Image format: auto (webp if cwebp present, else jpg), webp, jpg, png
  --quality <1..100>  WebP/JPEG quality (default 88)
  --max-width <px>    Max output image width (default 1600)
  --limit <n>         Max detected marks (default 0 = unlimited)
  --no-zones          Disable 6-zone color grid; use plain numeric marks 1..N
  --raw               Also save an unmarked raw image alongside marked output
  --no-overlay        Hide pointer feedback and the last-click ring
  --force             Skip visual drift checks, keeping the same window
  --plain             Print compact human-readable lines instead of JSON
`

type globalOpts struct {
	session   string
	dir       string
	format    string
	quality   int
	maxWidth  int
	limit     int
	keepRaw   bool
	noZones   bool
	noOverlay bool
	force     bool
	plain     bool
}

// Main runs ir cu with arguments following the subcommand.
func Main(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = os.Stdout.WriteString(usage)
		return 0
	}
	if args[0] == "version" || args[0] == "--version" {
		fmt.Println("ir-cu", Version)
		return 0
	}
	if args[0] == "_pointer" {
		cu.RunPointer()
		return 0
	}
	if args[0] == "_vdisplay" {
		return runVDisplayDaemon(args[1:])
	}

	g, cmd, rest, err := parseGlobals(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ir cu: %v\n", err)
		return 2
	}
	if cmd == "" || cmd == "help" || cmd == "-h" || cmd == "--help" {
		_, _ = os.Stdout.WriteString(usage)
		return 0
	}
	if cmd == "version" {
		fmt.Println("ir-cu", Version)
		return 0
	}

	sessDir, err := cu.DefaultSessionDir(g.dir, g.session)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ir cu: %v\n", err)
		return 1
	}

	backend, err := cu.NewNativeBackend()
	if err != nil {
		fmt.Fprintf(os.Stderr, "ir cu: %v\n", err)
		return 1
	}
	if closer, ok := backend.(io.Closer); ok {
		defer closer.Close()
	}
	eng, err := cu.NewEngine(backend, cu.Options{
		SessionDir: sessDir,
		Format:     g.format,
		Quality:    g.quality,
		Limit:      g.limit,
		MaxWidth:   g.maxWidth,
		KeepRaw:    g.keepRaw,
		NoZones:    g.noZones,
		NoOverlay:  g.noOverlay,
		Force:      g.force,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "ir cu: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cmd == "run" {
		return runScriptCmd(ctx, eng, rest, g.plain)
	}

	if cmd == "record" {
		fmt.Fprintln(os.Stderr, "ir cu: record works in a script: ir cu run")
		return 2
	}
	res, err := dispatchAction(ctx, eng, cmd, rest)
	eng.Release()
	if err != nil {
		if ue, ok := err.(usageError); ok {
			fmt.Fprintln(os.Stderr, ue.msg)
			return 2
		}
		fmt.Fprintf(os.Stderr, "ir cu: %v\n", err)
		return 1
	}
	return finish(res, nil, g.plain)
}

type usageError struct{ msg string }

func (u usageError) Error() string { return u.msg }

func dispatchAction(ctx context.Context, eng *cu.Engine, cmd string, rest []string) (any, error) {
	switch cmd {
	case "help", "-h", "--help":
		return strings.TrimSpace(usage), nil
	case "version":
		return "ir-cu " + Version, nil
	case "status":
		return eng.Status()

	case "windows":
		if len(rest) == 1 && rest[0] == "--all" {
			return eng.AllWindows()
		}
		if len(rest) != 0 {
			return nil, usageError{"usage: ir cu windows [--all]"}
		}
		return eng.Windows()

	case "display":
		return dispatchDisplay(eng, rest)

	case "record":
		if len(rest) == 1 && rest[0] == "start" {
			return eng.RecordStart()
		}
		if len(rest) == 1 && rest[0] == "stop" {
			return eng.RecordStop()
		}
		return nil, usageError{"usage: record start | stop, in a script, after a shot"}

	case "shot":
		fs := newFS("shot")
		display := fs.Int("display", 0, "display index")
		vdisp := fs.Bool("vdisplay", false, "capture the active virtual display")
		window := fs.String("window", "", "background window id or app/title substring")
		if err := fs.Parse(reorderFlags(rest, map[string]bool{"vdisplay": true})); err != nil {
			return nil, usageError{err.Error()}
		}
		if *vdisp {
			return eng.ShotVirtualDisplay(ctx)
		}
		if *window != "" {
			return eng.ShotWindow(ctx, *window)
		}
		return eng.Shot(ctx, *display)

	case "zoom":
		fs := newFS("zoom")
		size := fs.Int("size", 640, "crop width in raw pixels")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return nil, usageError{err.Error()}
		}
		if fs.NArg() != 1 {
			return nil, usageError{"usage: ir cu zoom <A..F|target> [--size 640]"}
		}
		return eng.Zoom(fs.Arg(0), *size)

	case "resolve":
		fs := newFS("resolve")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return nil, usageError{err.Error()}
		}
		if fs.NArg() != 1 {
			return nil, usageError{"usage: ir cu resolve <target>"}
		}
		return eng.Resolve(fs.Arg(0))

	case "click":
		fs := newFS("click")
		pf := pressFlags(fs)
		double := fs.Bool("double", false, "double click")
		if err := fs.Parse(reorderFlags(rest, pressBools("double"))); err != nil {
			return nil, usageError{err.Error()}
		}
		if fs.NArg() != 1 {
			return nil, usageError{"usage: ir cu click <target> [--right|--middle|--double] [--mods cmd+shift] [--hold <s>]"}
		}
		p, err := pf.press()
		if err != nil {
			return nil, usageError{"ir cu: " + err.Error()}
		}
		if *double {
			p.Count = 2
		}
		return eng.Click(ctx, fs.Arg(0), p)

	case "hover":
		fs := newFS(cmd)
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return nil, usageError{err.Error()}
		}
		if fs.NArg() != 1 {
			return nil, usageError{"usage: ir cu hover <target>"}
		}
		return eng.Hover(ctx, fs.Arg(0))

	case "move":
		fs := newFS(cmd)
		hold := fs.Float64("hold", 0, "seconds the button stays at target")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return nil, usageError{err.Error()}
		}
		if fs.NArg() != 1 {
			return nil, usageError{"usage: ir cu move <target> [--hold <s>]"}
		}
		stay, err := holdFor(*hold)
		if err != nil {
			return nil, usageError{"ir cu: " + err.Error()}
		}
		return eng.Move(ctx, fs.Arg(0), stay)

	case "drag", "down":
		fs := newFS(cmd)
		pf := pressFlags(fs)
		if err := fs.Parse(reorderFlags(rest, pressBools())); err != nil {
			return nil, usageError{err.Error()}
		}
		if cmd == "drag" && fs.NArg() < 2 || cmd == "down" && fs.NArg() != 1 {
			if cmd == "down" {
				return nil, usageError{"usage: ir cu down <target> [--right|--middle] [--mods cmd+shift] [--hold <s>]"}
			}
			return nil, usageError{"usage: ir cu drag <from> [<via>...] <to> [--right|--middle] [--mods cmd+shift] [--hold <s>]"}
		}
		p, err := pf.press()
		if err != nil {
			return nil, usageError{"ir cu: " + err.Error()}
		}
		if cmd == "down" {
			return eng.Down(ctx, fs.Arg(0), p)
		}
		return eng.Drag(ctx, fs.Args(), p)

	case "up":
		fs := newFS("up")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return nil, usageError{err.Error()}
		}
		if fs.NArg() > 1 {
			return nil, usageError{"usage: ir cu up [target]"}
		}
		return eng.Up(ctx, fs.Arg(0))

	case "scroll":
		fs := newFS("scroll")
		dx := fs.Int("dx", 0, "horizontal ticks")
		dy := fs.Int("dy", 0, "vertical ticks (negative = down, positive = up)")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return nil, usageError{err.Error()}
		}
		target := "here"
		switch fs.NArg() {
		case 0:
		case 1:
			if *dy == 0 && *dx == 0 {
				if v, err := strconv.Atoi(fs.Arg(0)); err == nil {
					*dy = v
				} else {
					target = fs.Arg(0)
				}
			} else {
				target = fs.Arg(0)
			}
		case 2:
			target = fs.Arg(0)
			if *dy == 0 {
				v, err := strconv.Atoi(fs.Arg(1))
				if err != nil {
					return nil, usageError{"usage: ir cu scroll [target] <dy> | [target] --dy <ticks> [--dx <ticks>]"}
				}
				*dy = v
			}
		default:
			return nil, usageError{"usage: ir cu scroll [target] <dy> | [target] --dy <ticks> [--dx <ticks>]"}
		}
		return eng.Scroll(ctx, target, *dx, *dy)

	case "pinch":
		fs := newFS("pinch")
		delta := fs.Int("delta", 0, "zoom steps (positive = zoom in, negative = zoom out)")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return nil, usageError{err.Error()}
		}
		target := "here"
		if fs.NArg() == 1 {
			target = fs.Arg(0)
		} else if fs.NArg() > 1 {
			return nil, usageError{"usage: ir cu pinch [target] --delta <steps>"}
		}
		return eng.Pinch(ctx, target, *delta)

	case "type":
		fs := newFS("type")
		paste := fs.Bool("paste", false, "force clipboard paste")
		if err := fs.Parse(reorderFlags(rest, map[string]bool{"paste": true})); err != nil {
			return nil, usageError{err.Error()}
		}
		if fs.NArg() < 1 {
			return nil, usageError{"usage: ir cu type <text> [--paste]"}
		}
		text := strings.Join(fs.Args(), " ")
		return eng.Type(ctx, text, *paste)

	case "key":
		fs := newFS("key")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return nil, usageError{err.Error()}
		}
		if fs.NArg() != 1 {
			return nil, usageError{"usage: ir cu key <combo>"}
		}
		return eng.Key(ctx, fs.Arg(0))

	default:
		return nil, usageError{fmt.Sprintf("ir cu: unknown command %q\n\n%s", cmd, usage)}
	}
}

// scriptCommands are what a line of a script may begin with.
var scriptCommands = map[string]bool{
	"help": true, "-h": true, "--help": true, "version": true, "status": true, "windows": true, "display": true,
	"record": true, "shot": true, "zoom": true, "resolve": true, "click": true, "hover": true, "move": true, "drag": true,
	"down": true, "up": true, "scroll": true, "pinch": true, "type": true, "key": true,
}

type pressOpts struct {
	right, middle *bool
	button        *string
	mods          *string
	hold          *float64
}

// pressFlags are the flags every mouse press takes.
func pressFlags(fs *flag.FlagSet) pressOpts {
	return pressOpts{
		right:  fs.Bool("right", false, "right button"),
		middle: fs.Bool("middle", false, "middle button"),
		button: fs.String("button", "", "mouse button: left, right, or middle"),
		mods:   fs.String("mods", "", "modifiers held, e.g. cmd+shift"),
		hold:   fs.Float64("hold", 0, "seconds the button stays down"),
	}
}

func pressBools(more ...string) map[string]bool {
	m := map[string]bool{"right": true, "middle": true}
	for _, k := range more {
		m[k] = true
	}
	return m
}

func (o pressOpts) press() (cu.Press, error) {
	p := cu.Press{Button: cu.ButtonLeft}
	if rawBtn := strings.ToLower(strings.TrimSpace(*o.button)); rawBtn != "" {
		switch rawBtn {
		case "left":
			p.Button = cu.ButtonLeft
		case "right":
			p.Button = cu.ButtonRight
		case "middle", "center":
			p.Button = cu.ButtonMiddle
		default:
			return p, fmt.Errorf("invalid --button %q (use left, right, or middle)", *o.button)
		}
	}
	if *o.right {
		p.Button = cu.ButtonRight
	} else if *o.middle {
		p.Button = cu.ButtonMiddle
	}
	mods, err := cu.ParseModifiers(*o.mods)
	if err != nil {
		return p, err
	}
	p.Mods = mods
	p.Hold, err = holdFor(*o.hold)
	return p, err
}

func holdFor(seconds float64) (time.Duration, error) {
	if !(seconds >= 0 && seconds <= cu.MaxHold.Seconds()) {
		return 0, fmt.Errorf("--hold must be 0..%g seconds", cu.MaxHold.Seconds())
	}
	return time.Duration(seconds * float64(time.Second)), nil
}

func newFS(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("ir cu "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func parseGlobals(args []string) (globalOpts, string, []string, error) {
	g := globalOpts{
		session:  "default",
		format:   "auto",
		quality:  cu.DefaultQuality,
		maxWidth: cu.DefaultMaxWidth,
		limit:    cu.DefaultLimit,
	}
	boolGlobals := map[string]bool{"raw": true, "no-zones": true, "no-overlay": true, "force": true, "plain": true}
	valGlobals := map[string]bool{"session": true, "dir": true, "format": true, "quality": true, "max-width": true, "limit": true}

	var gFlags, rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 && !isNegativeNumber(a) {
			rawName := strings.TrimLeft(a, "-")
			name, _, hasEq := strings.Cut(rawName, "=")
			if boolGlobals[name] {
				gFlags = append(gFlags, a)
				continue
			}
			if valGlobals[name] {
				gFlags = append(gFlags, a)
				if !hasEq && i+1 < len(args) {
					i++
					gFlags = append(gFlags, args[i])
				}
				continue
			}
		}
		rest = append(rest, a)
	}

	fs := newFS("")
	fs.StringVar(&g.session, "session", g.session, "")
	fs.StringVar(&g.dir, "dir", g.dir, "")
	fs.StringVar(&g.format, "format", g.format, "")
	fs.IntVar(&g.quality, "quality", g.quality, "")
	fs.IntVar(&g.maxWidth, "max-width", g.maxWidth, "")
	fs.IntVar(&g.limit, "limit", g.limit, "")
	fs.BoolVar(&g.keepRaw, "raw", false, "")
	fs.BoolVar(&g.noZones, "no-zones", false, "")
	fs.BoolVar(&g.noOverlay, "no-overlay", false, "")
	fs.BoolVar(&g.force, "force", false, "")
	fs.BoolVar(&g.plain, "plain", false, "")
	if err := fs.Parse(gFlags); err != nil {
		return g, "", nil, err
	}
	if len(rest) == 0 {
		return g, "", nil, nil
	}
	return g, rest[0], rest[1:], nil
}

// reorderFlags moves flags appearing after positional args to the front so callers
// can write either `ir cu click --hold 1 12` or `ir cu click 12 --hold 1`.
func reorderFlags(args []string, boolFlags map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 && !isNegativeNumber(a) {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if strings.Contains(name, "=") || boolFlags[name] {
				continue
			}
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else {
			pos = append(pos, a)
		}
	}
	return append(flags, pos...)
}

func isNegativeNumber(s string) bool {
	if len(s) < 2 || s[0] != '-' {
		return false
	}
	return s[1] >= '0' && s[1] <= '9'
}

func finish(res any, err error, plain bool) int {
	if err != nil {
		fmt.Fprintf(os.Stderr, "ir cu: %v\n", err)
		return 1
	}
	if plain {
		printPlain(os.Stdout, res)
		return 0
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(res); err != nil {
		fmt.Fprintf(os.Stderr, "ir cu: encode json: %v\n", err)
		return 1
	}
	return 0
}

const (
	offscreenNote  = "note: the window is not on the screen now (on another Space, minimized or hidden); its picture can be an old one, and changed=false does not mean the action failed"
	unverifiedNote = "note: ax_unverified: the text was handed to the field, which still reads as before; it can be read-only, or take single keys alone (key 1)"
	coveredNote    = "note: other windows cover the window; some apps stop drawing then, so its picture can be an old one, and changed=false does not mean the action failed"
)

func printPlain(w io.Writer, res any) {
	switch v := res.(type) {
	case string:
		fmt.Fprintln(w, v)
	case cu.StatusResult:
		fmt.Fprintf(w, "os=%s/%s screen_recording=%v accessibility=%v webp=%q\n",
			v.OS, v.Arch, v.Permissions.ScreenRecording, v.Permissions.Accessibility, v.WebPEncoder)
		for _, d := range v.Displays {
			fmt.Fprintf(w, "display[%d] id=%d main=%v logical=%.0fx%.0f pixel=%dx%d scale=%.2f origin=(%.0f,%.0f)\n",
				d.Index, d.ID, d.Main, d.LogicalW, d.LogicalH, d.PixelW, d.PixelH, d.Scale, d.OriginX, d.OriginY)
		}
		if v.Permissions.Hint != "" {
			fmt.Fprintf(w, "hint: %s\n", v.Permissions.Hint)
		}
	case []cu.Window:
		for _, win := range v {
			fmt.Fprintf(w, "id=%d pid=%d app=%q title=%q onscreen=%v bounds=(%.0f,%.0f %.0fx%.0f)\n",
				win.ID, win.PID, win.App, win.Title, !win.Offscreen, win.OriginX, win.OriginY, win.LogicalW, win.LogicalH)
		}
	case cu.Window:
		fmt.Fprintf(w, "id=%d pid=%d app=%q title=%q bounds=(%.0f,%.0f %.0fx%.0f)\n",
			v.ID, v.PID, v.App, v.Title, v.OriginX, v.OriginY, v.LogicalW, v.LogicalH)
	case cu.VirtualDisplayInfo:
		if !v.Active {
			fmt.Fprintln(w, "active=false")
			return
		}
		fmt.Fprintf(w, "active=true pid=%d display_id=%d index=%d", v.PID, v.DisplayID, v.DisplayIndex)
		if v.Display != nil {
			fmt.Fprintf(w, " origin=(%.0f,%.0f) size=%.0fx%.0f scale=%.2f",
				v.Display.OriginX, v.Display.OriginY, v.Display.LogicalW, v.Display.LogicalH, v.Display.Scale)
		}
		fmt.Fprintln(w)
	case cu.StepResult:
		changed := ""
		if v.Changed != nil {
			changed = fmt.Sprintf(" changed=%v reason=%s", *v.Changed, v.SettledReason)
		}
		extra := ""
		if v.Interrupted {
			extra += fmt.Sprintf(" interrupted=%s", v.InterruptReason)
		}
		if v.InputMethod != "" {
			extra += fmt.Sprintf(" method=%s", v.InputMethod)
		}
		if v.ZoomZone != "" {
			extra += fmt.Sprintf(" zoom=%s", v.ZoomZone)
		}
		if len(v.Zones) > 0 {
			keys := make([]string, 0, len(v.Zones))
			for k := range v.Zones {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			parts := make([]string, len(keys))
			for i, k := range keys {
				parts[i] = fmt.Sprintf("%s:%d", k, v.Zones[k])
			}
			extra += " zones=" + strings.Join(parts, ",")
		}
		if v.Background && v.Window != nil {
			extra += fmt.Sprintf(" window=%d(%s)", v.Window.ID, v.Window.App)
			if v.Window.Offscreen {
				extra += " onscreen=false"
			}
			if v.Window.Covered {
				extra += " covered=true"
			}
		}
		fmt.Fprintf(w, "seq=%d marks=%d out=%dx%d elapsed=%dms detect=%dms%s%s\nmarked=%s\n",
			v.Seq, v.MarksCount, v.Out.W, v.Out.H, v.ElapsedMS, v.DetectMS, changed, extra, v.Marked)
		if v.Window != nil && v.Window.Offscreen {
			fmt.Fprintln(w, offscreenNote)
		}
		if v.Window != nil && v.Window.Covered && v.Changed != nil && !*v.Changed {
			fmt.Fprintln(w, coveredNote)
		}
		if v.InputMethod == "ax_unverified" {
			fmt.Fprintln(w, unverifiedNote)
		}
		if v.Raw != "" {
			fmt.Fprintf(w, "raw=%s\n", v.Raw)
		}
	case cu.ResolveResult:
		fmt.Fprintf(w, "target=%s out=(%d,%d) pixel=(%d,%d) screen=(%.1f,%.1f) display=%d\n",
			v.Target, v.OutPt.X, v.OutPt.Y, v.PixelPt.X, v.PixelPt.Y, v.Screen.X, v.Screen.Y, v.Display)
	case RunResult:
		fmt.Fprintf(w, "completed=%d/%d", v.Completed, v.Total)
		if v.StoppedReason != "" {
			fmt.Fprintf(w, " stopped=%s", v.StoppedReason)
		}
		fmt.Fprintln(w)
		for _, s := range v.Steps {
			if s.info != "" {
				fmt.Fprintln(w, s.info)
				continue
			}
			st := ""
			if s.Changed != nil {
				st = fmt.Sprintf(" changed=%v(%s)", *s.Changed, s.SettledReason)
			}
			if s.InputMethod != "" {
				st += " method=" + s.InputMethod
			}
			if s.Offscreen {
				st += " onscreen=false"
			}
			if s.Covered {
				st += " covered=true"
			}
			if s.Interrupted {
				st += fmt.Sprintf(" interrupted=%s", s.InterruptReason)
			}
			if s.Error != "" {
				st += fmt.Sprintf(" error=%q", s.Error)
			}
			fmt.Fprintf(w, "  [%d/%d] %s -> seq=%d marks=%d %dms%s\n",
				s.Index, v.Total, s.Line, s.Seq, s.MarksCount, s.ElapsedMS, st)
		}
		if slices.ContainsFunc(v.Steps, func(s ScriptStepResult) bool { return s.Offscreen }) {
			fmt.Fprintln(w, offscreenNote)
		}
		if slices.ContainsFunc(v.Steps, func(s ScriptStepResult) bool { return s.Covered && s.Changed != nil && !*s.Changed }) {
			fmt.Fprintln(w, coveredNote)
		}
		if slices.ContainsFunc(v.Steps, func(s ScriptStepResult) bool { return s.InputMethod == "ax_unverified" }) {
			fmt.Fprintln(w, unverifiedNote)
		}
		if v.FinalMarked != "" {
			fmt.Fprintf(w, "final_marked=%s\n", v.FinalMarked)
		}
	default:
		_ = json.NewEncoder(w).Encode(res)
	}
}

func runVDisplayDaemon(args []string) int {
	fs := newFS("_vdisplay")
	w := fs.Int("width", 0, "width (0 = backend default)")
	h := fs.Int("height", 0, "height (0 = backend default)")
	hiDPI := fs.Bool("hidpi", false, "enable 2x HiDPI")
	noPiP := fs.Bool("no-pip", false, "disable floating PiP preview window")
	meta := fs.String("meta", "", "metadata json path")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if *meta == "" {
		fmt.Fprintln(os.Stderr, "ir cu _vdisplay: --meta is required")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := cu.RunVirtualDisplayDaemon(ctx, *w, *h, *hiDPI, !*noPiP, *meta); err != nil {
		fmt.Fprintf(os.Stderr, "ir cu _vdisplay: %v\n", err)
		return 1
	}
	return 0
}

func dispatchDisplay(eng *cu.Engine, args []string) (any, error) {
	if len(args) == 0 {
		return nil, usageError{"usage: ir cu display up [--width <px>] [--height <px>] [--hidpi] [--no-pip] | status | move <win> | pull <win> | down"}
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "up":
		fs := newFS("display up")
		w := fs.Int("width", 0, "virtual display width (default: match main display)")
		h := fs.Int("height", 0, "virtual display height (default: match main display)")
		hiDPI := fs.Bool("hidpi", false, "enable 2x HiDPI scaling (default: match main display when size omitted)")
		noPiP := fs.Bool("no-pip", false, "disable floating PiP preview window")
		if err := fs.Parse(reorderFlags(rest, map[string]bool{"hidpi": true, "no-pip": true})); err != nil {
			return nil, usageError{err.Error()}
		}
		return eng.DisplayUp(*w, *h, *hiDPI, !*noPiP)
	case "status":
		return eng.DisplayStatus()
	case "down":
		return eng.DisplayDown()
	case "move":
		if len(rest) != 1 {
			return nil, usageError{"usage: ir cu display move <window_id|app>"}
		}
		return eng.DisplayMove(rest[0])
	case "pull":
		if len(rest) != 1 {
			return nil, usageError{"usage: ir cu display pull <window_id|app>"}
		}
		return eng.DisplayPull(rest[0])
	default:
		return nil, usageError{fmt.Sprintf("ir cu display: unknown subcommand %q (use up, status, move, pull, down)", sub)}
	}
}
