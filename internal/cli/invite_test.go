package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
)

func TestInviteCmd(t *testing.T) {
	person, agent := daemonFor(t)

	// Without external access, ir invite explains that ir public is needed.
	if code, _, errs := runAs(person, "invite"); code != 1 || !strings.Contains(errs, "ir public") {
		t.Fatalf("invite without public: %d %q", code, errs)
	}

	if _, err := person.call("PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil); err != nil {
		t.Fatal(err)
	}

	// Default unnamed invite.
	if code, out, errs := runAs(person, "invite"); code != 0 || !strings.Contains(out, "https://ir.example.com/_ir/join#") || !strings.Contains(out, "用一次") {
		t.Fatalf("invite default: %d %q %q", code, out, errs)
	}

	// Named invite with flags before and after the positional name.
	if code, out, errs := runAs(person, "invite", "alice", "--admin"); code != 0 || !strings.Contains(out, "邀请  alice") || !strings.Contains(out, "https://ir.example.com/_ir/join#") {
		t.Fatalf("invite alice --admin: %d %q %q", code, out, errs)
	}
	if code, out, errs := runAs(person, "invite", "--bash", "--all", "bob"); code != 0 || !strings.Contains(out, "邀请  bob") || !strings.Contains(out, "https://ir.example.com/_ir/join#") {
		t.Fatalf("invite --bash --all bob: %d %q %q", code, out, errs)
	}

	// Verify server created pending invites for alice and bob.
	var apps api.Apps
	if _, err := person.call("GET", "/v1/internal/apps", nil, &apps); err != nil {
		t.Fatal(err)
	}
	byName := map[string]api.PendingInvite{}
	for _, inv := range apps.Invites {
		byName[inv.Name] = inv
	}
	if _, ok := byName["alice"]; !ok {
		t.Fatalf("alice invite missing from apps.Invites: %+v", apps.Invites)
	}
	if _, ok := byName["bob"]; !ok {
		t.Fatalf("bob invite missing from apps.Invites: %+v", apps.Invites)
	}

	// --for <existing login> issues a one-time device login link.
	t.Setenv("IRIDIUM_SOCKET", person.cfg.SocketPath())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", os.Getenv("XDG_STATE_HOME"))
	var out, errs bytes.Buffer
	if code := localLoginCmd("", &out, &errs); code != 0 {
		t.Fatalf("ir login: %d %s", code, errs.String())
	}
	l, ok := keptLocal(person.cfg.SocketPath())
	if !ok {
		t.Fatal("no local login kept")
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", os.Getenv("XDG_STATE_HOME"))

	if code, out, errs := runAs(person, "invite", "--for", l.Name); code != 0 || !strings.Contains(out, "登录  "+l.Name) || !strings.Contains(out, "https://ir.example.com/_ir/join#") {
		t.Fatalf("invite --for %s: %d %q %q", l.Name, code, out, errs)
	}

	// Agent calling ir invite gets a pending approval need, never the secret link.
	if code, out, errs := runAs(agent, "invite", "tab"); code != 0 || !strings.Contains(out, "等待批准") || strings.Contains(out+errs, "/_ir/join") {
		t.Fatalf("agent invite: %d %q %q", code, out, errs)
	}
	// Agent cannot issue --for device links.
	if code, out, errs := runAs(agent, "invite", "--for", l.Name); code != 1 || strings.Contains(out+errs, "/_ir/join") {
		t.Fatalf("agent invite --for: %d %q %q", code, out, errs)
	}

	// Invalid flag combinations and help.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"invite", "--for", l.Name, "extra"}, "--for"},
		{[]string{"invite", "--for", l.Name, "--admin"}, "--for"},
		{[]string{"invite", "--for", ""}, "--for"},
		{[]string{"invite", "a", "b"}, "usage: ir invite"},
		{[]string{"invite", "--nope"}, "Run 'ir invite --help'"},
	} {
		code, _, errs := runAs(person, tc.args...)
		if code != 2 || !strings.Contains(errs, tc.want) {
			t.Errorf("%v: code=%d errs=%q, want code 2 containing %q", tc.args, code, errs, tc.want)
		}
	}
	if code, out, _ := runAs(person, "invite", "--help"); code != 0 || !strings.Contains(out, "--for") || !strings.Contains(out, "--admin") {
		t.Fatalf("invite --help: %d %q", code, out)
	}

	// Sanity check that the agent's pending invite actually landed in /v1/internal/needs.
	var needs api.Needs
	if _, err := person.call("GET", "/v1/internal/needs", nil, &needs); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(needs)
	if !strings.Contains(string(raw), `"tab"`) {
		t.Fatalf("pending invite need for tab missing: %s", raw)
	}
}

func TestInviteCmdRequestPayload(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want api.NewInvite
	}{
		{nil, api.NewInvite{}},
		{[]string{"alice"}, api.NewInvite{Name: "alice"}},
		{[]string{"alice", "--admin"}, api.NewInvite{Name: "alice", Admin: true}},
		{[]string{"--bash", "--all", "bob"}, api.NewInvite{Name: "bob", Bash: true, All: true}},
		{[]string{"--for", "kumo"}, api.NewInvite{Login: "kumo"}},
	} {
		var got api.NewInvite
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodPost || r.URL.Path != "/v1/internal/invites" {
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Fatal(err)
			}
			body, _ := json.Marshal(api.Invite{ID: "i1", Name: got.Name, URL: "https://ir.example.com/_ir/join#tok"})
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, nil
		})}
		e := adminEnv{client: client, tty: true, stdin: strings.NewReader("")}
		var out, errs bytes.Buffer
		if code := inviteCmd(e, tc.args, &out, &errs); code != 0 {
			t.Fatalf("%v: code=%d errs=%q", tc.args, code, errs.String())
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%v: sent %+v, want %+v", tc.args, got, tc.want)
		}
	}
}

func TestUnknownCommandAndHelpFormat(t *testing.T) {
	// Unknown command prints a short error without dumping the full help wall.
	var out, errs bytes.Buffer
	if code := run([]string{"totallyunknown"}, &out, &errs); code != 1 {
		t.Fatalf("unknown command exit=%d, want 1", code)
	}
	if out.Len() != 0 {
		t.Errorf("unknown command wrote to stdout: %q", out.String())
	}
	errText := errs.String()
	if !strings.Contains(errText, `ir: unknown command "totallyunknown"`) || !strings.Contains(errText, "Run 'ir --help' for usage.") {
		t.Errorf("unexpected unknown command error: %q", errText)
	}
	if strings.Contains(errText, "Service:") || strings.Contains(errText, "Tools & Automation:") || strings.Count(errText, "\n") > 3 {
		t.Errorf("unknown command error is too verbose:\n%s", errText)
	}

	// Typo triggers a concise "Did you mean?" hint.
	errs.Reset()
	if code := run([]string{"invte"}, &out, &errs); code != 1 {
		t.Fatalf("typo exit=%d, want 1", code)
	}
	if !strings.Contains(errs.String(), "Did you mean?\n  ir invite") {
		t.Errorf("typo missing suggestion:\n%s", errs.String())
	}

	// Unknown help topic also stays short.
	errs.Reset()
	if code := run([]string{"help", "nonexistentcmd"}, &out, &errs); code != 1 || !strings.Contains(errs.String(), `unknown help topic "nonexistentcmd"`) {
		t.Errorf("unknown help topic: code=%d errs=%q", code, errs.String())
	}

	// ir --help is cleanly formatted, reasonably narrow, and includes invite/public/app/cu.
	out.Reset()
	errs.Reset()
	if code := run([]string{"--help"}, &out, &errs); code != 0 || errs.Len() != 0 {
		t.Fatalf("--help: code=%d errs=%q", code, errs.String())
	}
	help := out.String()
	for _, want := range []string{"ir invite", "ir public", "ir app", "ir cu", "ir server", "ir <command> --help"} {
		if !strings.Contains(help, want) {
			t.Errorf("Help missing %q", want)
		}
	}
	if strings.Contains(help, "unix socket") {
		t.Errorf("Help still mentions unix socket:\n%s", help)
	}
	for _, line := range strings.Split(help, "\n") {
		if len(line) > 88 {
			t.Errorf("Help line too wide (%d chars): %q", len(line), line)
		}
	}
}
