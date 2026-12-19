package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/irhelp"
)

const inviteUsageLine = "usage: ir invite [name] [--admin] [--bash] [--all] [--for <login>]"

// inviteCmd is ir invite: create a one-time invite link for a new login, or (--for <login>) a
// one-time device login link for an existing login (POST /v1/internal/invites).
func inviteCmd(e adminEnv, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("invite", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	admin := fs.Bool("admin", false, "")
	bash := fs.Bool("bash", false, "")
	all := fs.Bool("all", false, "")
	forLogin := fs.String("for", "", "")

	rest := args
	var tail []string
	if i := slices.Index(args, "--"); i >= 0 {
		rest, tail = args[:i], args[i+1:]
	}
	var pos []string
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(stdout, irhelp.Command("invite"))
				return 0
			}
			fmt.Fprintf(stderr, "ir invite: %v\nRun 'ir invite --help' for usage.\n", err)
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	pos = append(pos, tail...)

	forSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "for" {
			forSet = true
		}
	})
	login := strings.TrimSpace(*forLogin)
	if forSet && login == "" {
		fmt.Fprintln(stderr, "ir invite: --for requires a login name")
		fmt.Fprintln(stderr, inviteUsageLine)
		return 2
	}
	if len(pos) > 1 {
		fmt.Fprintln(stderr, inviteUsageLine)
		return 2
	}
	name := ""
	if len(pos) == 1 {
		name = pos[0]
	}
	if login != "" && (name != "" || *admin || *bash || *all) {
		fmt.Fprintln(stderr, "ir invite: --for cannot be combined with a new login name or --admin/--bash/--all")
		fmt.Fprintln(stderr, inviteUsageLine)
		return 2
	}

	req := api.NewInvite{
		Name:  name,
		Admin: *admin,
		Bash:  *bash,
		All:   *all,
		Login: login,
	}
	var raw json.RawMessage
	code, err := e.call(http.MethodPost, "/v1/internal/invites", req, &raw)
	if err != nil {
		return failed(stderr, "invite", err)
	}
	if code == http.StatusAccepted {
		var p api.Pending
		if err := json.Unmarshal(raw, &p); err != nil {
			return failed(stderr, "invite", err)
		}
		fmt.Fprintf(stdout, "等待批准  %s\n", p.Need.ID)
		return 0
	}
	var inv api.Invite
	if err := json.Unmarshal(raw, &inv); err != nil {
		return failed(stderr, "invite", err)
	}
	label := "邀请"
	if req.Login != "" {
		label = "登录"
	}
	if inv.Name != "" {
		fmt.Fprintf(stdout, "%s  %s\n", label, inv.Name)
	}
	if inv.ExpiresAt > 0 {
		fmt.Fprintf(stdout, "链接  %s（%s 前有效，用一次）\n", inv.URL, hhmm(inv.ExpiresAt))
	} else {
		fmt.Fprintf(stdout, "链接  %s（用一次）\n", inv.URL)
	}
	return 0
}
