package icu

import (
	"fmt"
	"runtime"
	"strings"
)

// Modifier is a platform-independent keyboard modifier.
type Modifier string

const (
	ModShift Modifier = "shift"
	ModCtrl  Modifier = "ctrl"
	ModAlt   Modifier = "alt"
	ModMeta  Modifier = "meta" // Command on macOS, Win/Super on Windows/Linux.
)

// KeyCode is a canonical key name understood by all backends.
type KeyCode string

var canonicalKeys = map[string]KeyCode{
	"a": "a", "b": "b", "c": "c", "d": "d", "e": "e", "f": "f", "g": "g",
	"h": "h", "i": "i", "j": "j", "k": "k", "l": "l", "m": "m", "n": "n",
	"o": "o", "p": "p", "q": "q", "r": "r", "s": "s", "t": "t", "u": "u",
	"v": "v", "w": "w", "x": "x", "y": "y", "z": "z",
	"0": "0", "1": "1", "2": "2", "3": "3", "4": "4",
	"5": "5", "6": "6", "7": "7", "8": "8", "9": "9",
	"-": "-", "minus": "-", "=": "=", "equal": "=", "equals": "=", "plus": "=",
	"[": "[", "]": "]", "\\": "\\", ";": ";", "'": "'", ",": ",", ".": ".", "/": "/", "`": "`",
	"enter": "enter", "return": "enter", "ret": "enter",
	"tab":   "tab",
	"space": "space", "spc": "space",
	"backspace": "backspace", "bs": "backspace", "bksp": "backspace",
	"delete": "delete", "del": "delete", "forwarddelete": "delete",
	"esc": "esc", "escape": "esc",
	"up": "up", "down": "down", "left": "left", "right": "right",
	"home": "home", "end": "end",
	"pageup": "pageup", "pgup": "pageup",
	"pagedown": "pagedown", "pgdn": "pagedown",
	"f1": "f1", "f2": "f2", "f3": "f3", "f4": "f4", "f5": "f5", "f6": "f6",
	"f7": "f7", "f8": "f8", "f9": "f9", "f10": "f10", "f11": "f11", "f12": "f12",
}

// ParseKeyCombo parses expressions like "cmd+shift+p", "mod+l", "ctrl+c", or "enter".
// The "mod" alias resolves to Meta (Command) on macOS and Ctrl on Windows/Linux.
func ParseKeyCombo(combo string) ([]Modifier, KeyCode, error) {
	return parseKeyComboForOS(combo, runtime.GOOS)
}

func parseKeyComboForOS(combo, goos string) ([]Modifier, KeyCode, error) {
	s := strings.TrimSpace(combo)
	if s == "" {
		return nil, "", fmt.Errorf("empty key combo")
	}
	parts := strings.Split(s, "+")
	var mods []Modifier
	seen := map[Modifier]bool{}
	var key KeyCode

	for i, raw := range parts {
		tok := strings.ToLower(strings.TrimSpace(raw))
		if tok == "" {
			// Handle trailing "+" meaning the plus/equal key, e.g. "cmd++".
			if i == len(parts)-1 && len(parts) >= 2 && parts[i-1] == "" {
				tok = "plus"
			} else if i == len(parts)-1 && i > 0 {
				continue
			} else {
				continue
			}
		}
		isLast := i == len(parts)-1
		if m, ok := parseModifier(tok, goos); ok {
			if !isLast {
				if !seen[m] {
					seen[m] = true
					mods = append(mods, m)
				}
				continue
			}
			// Modifier alone not supported as primary key; reject clearly.
			return nil, "", fmt.Errorf("key combo %q has no primary key", combo)
		}
		if !isLast {
			return nil, "", fmt.Errorf("unknown modifier %q in %q", raw, combo)
		}
		k, ok := canonicalKeys[tok]
		if !ok {
			return nil, "", fmt.Errorf("unknown key %q in %q", raw, combo)
		}
		key = k
	}
	if key == "" {
		// Handle "cmd++" where Split gave ["cmd", "", ""].
		if strings.HasSuffix(s, "++") {
			key = "="
		} else {
			return nil, "", fmt.Errorf("key combo %q has no primary key", combo)
		}
	}
	return mods, key, nil
}

func parseModifier(tok, goos string) (Modifier, bool) {
	switch tok {
	case "shift":
		return ModShift, true
	case "ctrl", "control":
		return ModCtrl, true
	case "alt", "opt", "option":
		return ModAlt, true
	case "cmd", "command", "meta", "super", "win":
		return ModMeta, true
	case "mod":
		if goos == "darwin" {
			return ModMeta, true
		}
		return ModCtrl, true
	default:
		return "", false
	}
}

// ParseModifiers parses modifiers held with a mouse press, like "cmd+shift"
// or "mod". Empty is none.
func ParseModifiers(s string) ([]Modifier, error) {
	var mods []Modifier
	seen := map[Modifier]bool{}
	for _, raw := range strings.Split(s, "+") {
		tok := strings.ToLower(strings.TrimSpace(raw))
		if tok == "" {
			continue
		}
		m, ok := parseModifier(tok, runtime.GOOS)
		if !ok {
			return nil, fmt.Errorf("unknown modifier %q (shift, ctrl, alt, cmd, mod)", tok)
		}
		if !seen[m] {
			seen[m] = true
			mods = append(mods, m)
		}
	}
	return mods, nil
}
