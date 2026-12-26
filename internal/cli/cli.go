// Package cli is `ir`, the command line agents and you use to reach the local daemon over its
// unix socket, with the same API as the web page. The commands that manage
// interactive terminals, ir public and ir update are in admin.go.
package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/kumoSleeping/iridium/internal/agents"
	"github.com/kumoSleeping/iridium/internal/irhelp"
	"github.com/kumoSleeping/iridium/internal/tui"
)

// Help is ir --help (irhelp.Help).
const Help = irhelp.Help

// These commands consume local stdin, including when the session is hosted elsewhere.
var localTools = map[string]func([]string) int{}

// Main runs ir with args, giving the exit code.
// At another machine, or in an in-process agent session (IRIDIUM_URL/IRIDIUM_TOKEN or a host
// agent's scoped equivalent such as DSH_IRIDIUM_*), ir goes to that Iridium over HTTP (remote.go).
func Main(args []string) int {
	if len(args) > 0 {
		if cmd := localTools[args[0]]; cmd != nil {
			return cmd(args[1:])
		}
	}
	args = withStdinLine(args, os.Stdin) // shargs.go: before it is sent on, as its arguments
	if url, tok := agents.ForwardEnv(os.Getenv); url != "" && tok != "" {
		return ForwardAt(url, tok, args, os.Stdout, os.Stderr)
	}
	return run(args, os.Stdout, os.Stderr)
}

// commands are ir's commands by name. Each gets its arguments after the name.
var commands = map[string]func(e *env, args []string) int{
	"api":   cmdAPI,   // api.go: the API as it is
	"say":   cmdSay,   // said.go: words said in a channel, joined first
	"read":  cmdRead,  // said.go: what was said in a channel
	"find":  cmdFind,  // said.go: messages by their words
	"bot":   cmdBot,   // bot.go: a Bot made, connected, in and out of a channel
	"pack":  cmdPack,  // pack.go: check and import an appearance pack
	"utils": cmdUtils, // utils.go: maintenance tools (name pool, etc.)
	"sh":    cmdSh,    // shcp.go: a command line at a computer (ir api's shell, short)
	"cmd":   cmdCmd,   // shcp.go: a command line at a Windows computer, by cmd.exe
	"ps":    cmdPs,    // shcp.go: a command line at a Windows computer, by PowerShell
	"cp":    cmdCp,    // shcp.go: a file copied (ir api's files/copy, short)
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "help" && len(args) > 1 {
		topic := strings.Join(args[1:], " ")
		switch args[1] {
		case "cli", "chat":
			fmt.Fprint(stdout, chatUsage)
			return 0
		case "say":
			fmt.Fprint(stdout, sayUsage)
			return 0
		case "read":
			fmt.Fprint(stdout, readUsage)
			return 0
		case "find":
			fmt.Fprint(stdout, findUsage)
			return 0
		case "bot":
			fmt.Fprint(stdout, botUsage)
			return 0
		case "sh":
			fmt.Fprint(stdout, shUsage)
			return 0
		case "cmd":
			fmt.Fprint(stdout, cmdUsage)
			return 0
		case "ps":
			fmt.Fprint(stdout, psUsage)
			return 0
		case "cp":
			fmt.Fprint(stdout, cpUsage)
			return 0
		case "api":
			fmt.Fprint(stdout, irhelp.Find(args[2:]))
			return 0
		}
		if h := irhelp.Command(topic); h != "" {
			fmt.Fprint(stdout, h)
			return 0
		}
		if h := irhelp.Command(args[1]); h != "" {
			fmt.Fprint(stdout, h)
			return 0
		}
		fmt.Fprintf(stderr, "ir: unknown help topic %q\nRun 'ir --help' for usage.\n", topic)
		return 1
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stdout, Help)
		return 0
	}
	// ir cli: the chat at a terminal (chat.go), experimental for now (kumo, 2026-12-03).
	if args[0] == "cli" {
		if stdout == io.Writer(os.Stdout) && tui.IsTerminal(os.Stdin) && tui.IsTerminal(os.Stdout) {
			return chatCmd(args[1:], os.Stdin, os.Stdout, stderr)
		}
		fmt.Fprintf(stderr, "ir cli: for a terminal\n%s", chatUsage)
		return 2
	}
	// An admin command's help (irhelp.Command): -h is never one of its arguments. ir run's and ir
	// github's say it before the command they pass on (runCmd, githubCmd).
	if h := irhelp.Command(args[0]); h != "" && args[0] != "run" && args[0] != "github" && irhelp.Wants(args[1:]) {
		fmt.Fprint(stdout, h)
		return 0
	}
	// ir login, ir logout: this terminal's own login at another Iridium (login.go).
	switch args[0] {
	case "login":
		return loginCmd(args[1:], stdout, stderr)
	case "logout":
		return logoutCmd(args[1:], stdout, stderr)
	}
	if admin, ok := adminCommands[args[0]]; ok { // admin.go
		e, err := detect()
		if err != nil {
			return failed(stderr, args[0], err)
		}
		return admin(e, args[1:], stdout, stderr)
	}
	cmd := commands[args[0]]
	if cmd == nil {
		fmt.Fprintf(stderr, "ir: unknown command %q\n", args[0])
		if hint := suggestCommand(args[0]); hint != "" {
			fmt.Fprintf(stderr, "\nDid you mean?\n  ir %s\n\n", hint)
		}
		fmt.Fprintln(stderr, "Run 'ir --help' for usage.")
		return 1
	}
	return cmd(newEnv(stdout, stderr), args[1:])
}

// knownCommands lists all top-level ir commands for typo suggestions.
var knownCommands = []string{
	"app", "start", "stop", "status", "server", "serve",
	"public", "invite", "link", "login", "logout", "master", "computer", "bot", "cli",
	"api", "say", "read", "find", "sh", "cmd", "ps", "cp", "run", "icu", "cu", "see", "github", "pack", "utils",
	"help",
}

func suggestCommand(input string) string {
	in := strings.ToLower(strings.TrimSpace(input))
	if len(in) < 2 {
		return ""
	}
	maxDist := 1
	if len(in) >= 4 {
		maxDist = 2
	}
	best, bestDist := "", maxDist+1
	for _, c := range knownCommands {
		d := editDistance(in, c)
		if d < bestDist {
			best, bestDist = c, d
		}
	}
	if bestDist <= maxDist {
		return best
	}
	if len(in) >= 3 {
		var match string
		for _, c := range knownCommands {
			if strings.HasPrefix(c, in) {
				if match != "" {
					return ""
				}
				match = c
			}
		}
		return match
	}
	return ""
}

func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	curr := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i, ca := range ra {
		curr[0] = i + 1
		for j, cb := range rb {
			cost := 1
			if ca == cb {
				cost = 0
			}
			curr[j+1] = min(curr[j]+1, prev[j+1]+1, prev[j]+cost)
		}
		prev, curr = curr, prev
	}
	return prev[len(rb)]
}
