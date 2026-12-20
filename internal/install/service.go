package install

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/kumoSleeping/iridium/internal/cmdline"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/launchd"
)

// Service is what Install left of unit on this system, for iridium status.
type Service struct {
	File    string   // its unit file, plist or task file; "" none
	Command string   // the command it runs, as written there; "" not read
	Argv    []string // the same, word by word: the program first; none not read
	State   string   // the system's word for it (active, running, Ready...); "" not known
}

// unitFile is where Install writes unit on this system.
func unitFile(unit string) string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		return launchd.File(launchd.Dir(home), unit)
	case "windows":
		return filepath.Join(config.Default().StatePath(), unit+"-task.xml")
	}
	dir := filepath.Join(home, ".config", "systemd", "user")
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		dir = filepath.Join(d, "systemd", "user")
	}
	return filepath.Join(dir, unit+".service")
}

// Look is unit's service as Install made it, if it did.
func Look(unit string) Service {
	var s Service
	f := unitFile(unit)
	b, err := os.ReadFile(f)
	if err != nil {
		return s
	}
	s.File = f
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.Argv = argvOf(runtime.GOOS, b)
	switch runtime.GOOS {
	case "darwin":
		s.State = launchd.State(ctx, launchd.Domain(ctx), unit)
		if s.State == "" {
			s.State = "not loaded"
		}
		s.Command = strings.Join(s.Argv, " ")
	case "windows":
		if out, err := cmdline.Background(exec.CommandContext(ctx, "schtasks", "/Query", "/TN", unit, "/FO", "LIST")).Output(); err == nil {
			for l := range strings.Lines(string(out)) {
				if k, v, ok := strings.Cut(l, ":"); ok && strings.TrimSpace(k) == "Status" {
					s.State = strings.TrimSpace(v)
				}
			}
		}
		s.Command = strings.Join(s.Argv, " ")
	default:
		out, _ := exec.CommandContext(ctx, "systemctl", "--user", "is-active", unit+".service").Output()
		s.State = strings.TrimSpace(string(out))
		for l := range strings.Lines(string(b)) {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "ExecStart="); ok {
				s.Command = v
			}
		}
	}
	return s
}

// Uninstall stops unit and takes it away; the binary, the config and the state stay.
func Uninstall(unit string, out func(string, ...any)) error {
	f := unitFile(unit)
	if _, err := os.Stat(f); err != nil {
		return fmt.Errorf("no service %s here (%s)", unit, f)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		launchd.Unload(ctx, launchd.Run, launchd.Domain(ctx), unit)
	case "windows":
		_ = cmdline.Background(exec.CommandContext(ctx, "schtasks", "/End", "/TN", unit)).Run()
		if err := cmdline.Background(exec.CommandContext(ctx, "schtasks", "/Delete", "/TN", unit, "/F")).Run(); err != nil {
			return fmt.Errorf("schtasks /Delete: %w", err)
		}
	default:
		if err := exec.CommandContext(ctx, "systemctl", "--user", "disable", "--now", unit+".service").Run(); err != nil {
			return fmt.Errorf("systemctl --user disable --now %s.service: %w", unit, err)
		}
	}
	if err := os.Remove(f); err != nil {
		return err
	}
	if runtime.GOOS == "linux" {
		_ = exec.CommandContext(ctx, "systemctl", "--user", "daemon-reload").Run()
	}
	out("已停止并去掉 %s（%s）；程序、配置和状态都留着。", unit, f)
	return nil
}

// argvOf is the command a unit file written by Install runs (on goos: a systemd unit's ExecStart, a
// launchd plist's ProgramArguments, a task's Command and Arguments, UTF-16 as written), word by
// word; nil if none is found.
func argvOf(goos string, b []byte) []string {
	switch goos {
	case "darwin":
		return plistArgv(b)
	case "windows":
		var t struct {
			Command   string `xml:"Actions>Exec>Command"`
			Arguments string `xml:"Actions>Exec>Arguments"`
		}
		d := xml.NewDecoder(bytes.NewReader(fromUTF16(b)))
		d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
		if d.Decode(&t) != nil || t.Command == "" {
			return nil
		}
		return append([]string{t.Command}, splitLine(t.Arguments)...)
	}
	for l := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "ExecStart="); ok {
			return splitLine(v)
		}
	}
	return nil
}

// plistArgv is the strings of the array after the key ProgramArguments in a plist.
func plistArgv(b []byte) []string {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = false
	var argv []string
	key, inArgs, text := "", false, ""
	for {
		tok, err := d.Token()
		if err != nil {
			return argv
		}
		switch t := tok.(type) {
		case xml.StartElement:
			text = ""
			if t.Name.Local == "array" && key == "ProgramArguments" {
				inArgs = true
			}
		case xml.CharData:
			text += string(t)
		case xml.EndElement:
			switch {
			case t.Name.Local == "key":
				key = text
			case t.Name.Local == "array" && inArgs:
				return argv
			case t.Name.Local == "string" && inArgs:
				argv = append(argv, text)
			}
		}
	}
}

// fromUTF16 is b as UTF-8 when it is UTF-16LE with its byte order mark (a task file), else b.
func fromUTF16(b []byte) []byte {
	if len(b) < 2 || b[0] != 0xFF || b[1] != 0xFE {
		return b
	}
	u := make([]uint16, (len(b)-2)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2+2*i:])
	}
	s := strings.ReplaceAll(string(utf16.Decode(u)), "\r\n", "\n")
	return []byte(strings.Replace(s, `encoding="UTF-16"`, `encoding="UTF-8"`, 1))
}

// splitLine is a command line's words, as quote and the task's Arguments write them: "…" holds
// spaces, \" and \\ inside it a quote and a backslash; systemd's %% and $$ are % and $.
func splitLine(line string) []string {
	var out []string
	var w strings.Builder
	in, any := false, false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case in && c == '\\' && i+1 < len(line) && (line[i+1] == '"' || line[i+1] == '\\'):
			i++
			w.WriteByte(line[i])
		case c == '"':
			in, any = !in, true
		case !in && (c == ' ' || c == '\t'):
			if any || w.Len() > 0 {
				out = append(out, w.String())
			}
			w.Reset()
			any = false
		case (c == '%' || c == '$') && i+1 < len(line) && line[i+1] == c:
			i++
			w.WriteByte(c)
		default:
			w.WriteByte(c)
		}
	}
	if any || w.Len() > 0 {
		out = append(out, w.String())
	}
	return out
}
