package agy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/internal/agent"
	"github.com/kumoSleeping/iridium/internal/ctx/assemble"
)

func TestOpenCodeSteering(t *testing.T) {
	r := newRig(t)
	r.d = New(Options{OpenCode: true, Emit: r.emit, Logf: t.Logf})
	prog, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.d.Spawn(agent.SpawnOptions{Program: prog, Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	r.d.Attach(r.write, 1)
	r.answer(r.next("initialize"), `{"protocolVersion":1,"_meta":{"steering":{"supported":true}}}`)
	r.answer(r.next("session/new"), `{"sessionId":"ses_live"}`)
	r.opened()
	send(t, r.d, "first", "start")
	prompt := r.next("session/prompt")
	r.take()
	for _, outcome := range []string{"injected", "noRunningTurn", "promptRequired", "unknown"} {
		done := make(chan bool, 1)
		go func() {
			accepted, err := r.d.TrySteer(context.Background(), agent.Message{ID: outcome, Text: assemble.Input("follow up")})
			if (err != nil) != (outcome == "unknown") {
				t.Errorf("outcome %q: %v", outcome, err)
			}
			done <- accepted
		}()
		req := r.next("_session/steering")
		params := req["params"].(map[string]any)
		if params["sessionId"] != "ses_live" || params["prompt"].([]any)[0].(map[string]any)["text"] != "follow up" {
			t.Fatal(params)
		}
		r.answer(req, `{"outcome":"`+outcome+`"}`)
		if <-done != (outcome == "injected") {
			t.Fatal(outcome)
		}
	}
	events := r.take()
	if len(find[agent.TurnEnd](events)) != 0 || len(find[agent.Record](events)) != 1 {
		t.Fatal(events)
	}
	r.answer(prompt, `{"stopReason":"end_turn"}`)
	if len(find[agent.TurnEnd](r.take())) != 1 {
		t.Fatal("original prompt no longer owns the turn")
	}
}

// A new daemon reattaches to a holder without a second initialize.
func TestOpenCodeSteeringReplay(t *testing.T) {
	r := newRig(t)
	r.d = New(Options{OpenCode: true, Emit: r.emit, Logf: t.Logf})
	const supported = `{"protocolVersion":1,"_meta":{"steering":{"supported":true}}}`
	for _, proc := range []int{1, 2} {
		r.d.Attach(r.write, proc)
		r.d.ReplayInput([]byte(`{"id":"init","method":"initialize"}`))
		hello := supported
		if proc == 2 {
			hello = `{"protocolVersion":1}`
		}
		r.d.Feed([]byte(`{"id":"init","result":`+hello+` }`), true)
		r.d.Feed([]byte(`{"id":"other","result":`+supported+` }`), true)
		r.d.ReplayInput([]byte(`{"id":"resume","method":"session/resume","params":{"sessionId":"ses_live"}}`))
		r.d.Feed([]byte(`{"id":"resume","result":{"configOptions":[]}}`), true)
		r.d.ReplayInput([]byte(`{"id":"first","method":"session/prompt"}`))
		r.d.Feed([]byte(upd(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"original"}}`)), true)
		r.wrote = func(req map[string]any) {
			if proc != 1 || req["method"] != "_session/steering" {
				t.Fatal(req)
			}
			r.answer(req, `{"outcome":"injected"}`)
		}
		got, err := r.d.TrySteer(t.Context(), agent.Message{ID: "later", Text: assemble.Input("update")})
		if err != nil || got != (proc == 1) {
			t.Fatalf("process %d: accepted=%t err=%v", proc, got, err)
		}
	}
}

func startOpenCode(t *testing.T, o agent.SpawnOptions) (*rig, []string) {
	t.Helper()
	r := newRig(t)
	r.d = New(Options{OpenCode: true, Emit: r.emit, Logf: t.Logf})
	prog, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	o.Program, o.Session, o.Cwd = prog, "ir-oc", t.TempDir()
	spec, err := r.d.Spawn(o)
	if err != nil {
		t.Fatal(err)
	}
	r.d.Attach(r.write, 1)
	r.answer(r.next("initialize"), `{"protocolVersion":1}`)
	return r, spec.Env
}

// OpenCode 2.5.1 reports provider/model IDs through configOptions only.
func TestOpenCodeRole(t *testing.T) {
	dir := t.TempDir()
	prompt := filepath.Join(dir, "role prompt.md")
	if err := os.WriteFile(prompt, []byte("Role instructions"), 0600); err != nil {
		t.Fatal(err)
	}
	const model = "local/provider:high"
	r, env := startOpenCode(t, agent.SpawnOptions{SystemPromptFile: prompt, Model: model})
	if agent.GetEnv(env, "IRIDIUM_AGENT") != "opencode" || agent.GetEnv(env, "OPENCODE_IRIDIUM_SESSION") != "ir-oc" || !strings.Contains(agent.GetEnv(env, "OPENCODE_CONFIG_CONTENT"), filepath.ToSlash(prompt)) {
		t.Fatal("missing OpenCode role")
	}
	r.answer(r.next("session/new"), `{"sessionId":"ses_test","configOptions":[{"id":"model","currentValue":"local/base","options":[{"value":"local/base","name":"Base"},{"value":"local/provider:high","name":"Other"}]},{"id":"mode","currentValue":"build"}]}`)
	req := r.next("session/set_config_option")
	if p := req["params"].(map[string]any); p["configId"] != "model" || p["value"] != model {
		t.Fatal(p)
	}
	r.answer(req, config(model, "", "build"))
	r.opened()
	ev := r.take()
	h := find[agent.Hello](ev)[0]
	if len(h.Models) != 2 || !h.Models[0].Default || h.Models[1].Value != model || r.d.modelNow() != model {
		t.Fatal(h)
	}
}

func TestOpenCodeInstructions(t *testing.T) {
	t.Chdir(t.TempDir())
	const key = "OPENCODE_CONFIG_CONTENT"
	const file = "role prompt.md"
	base := []string{key + `={"instructions":["existing.md"],"model":"local/base"}`}
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if env, err := openCodeInstructions(base, file); err != nil || !slices.Equal(env, base) {
		t.Fatalf("empty prompt changed configuration: %v %v", env, err)
	}
	if err := os.WriteFile(file, []byte("Role"), 0600); err != nil {
		t.Fatal(err)
	}
	env, err := openCodeInstructions(base, file)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Instructions []string
		Model        string
	}
	if err := json.Unmarshal([]byte(agent.GetEnv(env, key)), &cfg); err != nil {
		t.Fatal(err)
	}
	abs, err := filepath.Abs(file)
	if err != nil || cfg.Model != "local/base" || !slices.Equal(cfg.Instructions, []string{"existing.md", filepath.ToSlash(abs)}) {
		t.Fatalf("merged configuration: %+v, %v", cfg, err)
	}
	for _, bad := range []string{`{`, `null`, `{"instructions":null}`, `{"instructions":[false]}`, `{"instructions":[null]}`} {
		if _, err := openCodeInstructions([]string{key + "=" + bad}, file); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

// The resume/load reply omits sessionId. Only load streams earlier turns.
func TestOpenCodeRestore(t *testing.T) {
	const cfg = `{"configOptions":[{"id":"model","currentValue":"local/base","options":[{"value":"local/base","name":"Base"}]}]}`
	for _, method := range []string{"session/resume", "session/load"} {
		t.Run(method, func(t *testing.T) {
			prompt := filepath.Join(t.TempDir(), "updated.md")
			if err := os.WriteFile(prompt, []byte("Updated role"), 0600); err != nil {
				t.Fatal(err)
			}
			history := method == "session/load"
			r, env := startOpenCode(t, agent.SpawnOptions{Resume: true, AgentSession: sid, History: history, SystemPromptFile: prompt})
			if !strings.Contains(agent.GetEnv(env, "OPENCODE_CONFIG_CONTENT"), filepath.ToSlash(prompt)) {
				t.Fatal("missing role on restore")
			}
			req := r.next(method)
			if req["params"].(map[string]any)["sessionId"] != sid {
				t.Fatal(req)
			}
			if history {
				r.feed(upd(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"old reply"}}`))
			}
			// No mode option means no mode switch.
			r.answer(req, cfg)
			r.opened()
			ev := r.take()
			if start := find[agent.Started](ev); len(start) != 1 || start[0].Session != sid || start[0].Model != "local/base" {
				t.Fatal(ev)
			}
			if history && (len(records(ev)) != 1 || records(ev)[0].Text != "old reply" || len(find[agent.TextDelta](ev)) != 0) {
				t.Fatalf("history must only be recorded: %v", ev)
			}

			// A new daemon takes up the existing holder and replays both logs.
			r.d = New(Options{OpenCode: true, Emit: r.emit, Logf: t.Logf})
			r.d.Attach(r.write, 1)
			r.d.ReplayInput([]byte(mustJSON(req)))
			r.d.Feed([]byte(`{"jsonrpc":"2.0","id":`+mustJSON(req["id"])+`,"result":`+cfg+`}`), true)
			send(t, r.d, "next", "hello")
			if p := r.next("session/prompt")["params"].(map[string]any); p["sessionId"] != sid {
				t.Fatal(p)
			}
		})
	}
}

func TestOpenCodeProbe(t *testing.T) {
	r, env := startOpenCode(t, agent.SpawnOptions{Probe: true})
	if agent.GetEnv(env, "OPENCODE_IRIDIUM_SESSION") != "" {
		t.Fatal("probe inherited session")
	}
	r.answer(r.next("session/new"), `{"sessionId":"ses_probe","configOptions":[{"id":"model","currentValue":"local/base","options":[{"value":"local/base","name":"Base"}]}]}`)
	req := r.next("session/delete")
	if req["params"].(map[string]any)["sessionId"] != "ses_probe" {
		t.Fatal(req)
	}
	r.answer(req, `{}`)
	r.opened()
	ev := r.take()
	if h := find[agent.Hello](ev); len(h) != 1 || len(h[0].Models) != 1 || len(find[agent.Started](ev)) != 0 || len(find[agent.GiveUp](ev)) != 0 {
		t.Fatal(ev)
	}
}

func TestOpenCodeRejectedModel(t *testing.T) {
	r, _ := startOpenCode(t, agent.SpawnOptions{Model: "local/gone", Mode: "plan"})
	r.answer(r.next("session/new"), `{"sessionId":"ses_test","configOptions":[{"id":"model","currentValue":"local/base"},{"id":"mode","currentValue":"build"}]}`)
	mode := r.next("session/set_config_option")
	if p := mode["params"].(map[string]any); p["configId"] != "mode" || p["value"] != "plan" {
		t.Fatal(p)
	}
	r.feed(upd(`{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","currentValue":"local/other"}]}`))
	r.answer(mode, config("local/other", "", "plan"))
	model := r.next("session/set_config_option")
	r.feed(`{"jsonrpc":"2.0","id":` + mustJSON(model["id"]) + `,"error":{"code":-32602,"message":"unknown model"}}`)
	r.opened()
	ev := r.take()
	if failed := find[agent.GiveUp](ev); len(failed) != 1 || !strings.Contains(failed[0].Why, "opencode: unknown model") || len(find[agent.Started](ev)) != 0 {
		t.Fatal(ev)
	}
}

func TestAntigravityPartialCatalog(t *testing.T) {
	d := newRig(t).d
	for _, frame := range []string{openedJSON, `{"configOptions":[{"id":"model","currentValue":"gemini-4-argon","options":[{"value":"gemini-4-argon"}]}]}`} {
		var o opened
		if err := json.Unmarshal([]byte(frame), &o); err != nil {
			t.Fatal(err)
		}
		d.learnLocked(&o)
	}
	if len(d.models) != 4 || !d.models[0].Default || !slices.Equal(d.models[0].Efforts, []string{"low", "medium", "high"}) {
		t.Fatal(d.models)
	}
}
