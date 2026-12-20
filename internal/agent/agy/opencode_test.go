package agy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/internal/agent"
)

// OpenCode 2.5.1 reports provider/model IDs through configOptions only.
func TestOpenCodeRole(t *testing.T) {
	r := newRig(t)
	r.d = New(Options{OpenCode: true, Emit: r.emit, Logf: t.Logf})
	dir := t.TempDir()
	prompt := filepath.Join(dir, "role prompt.md")
	if err := os.WriteFile(prompt, []byte("Role instructions"), 0600); err != nil {
		t.Fatal(err)
	}
	prog, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const model = "local/provider:high"
	spec, err := r.d.Spawn(agent.SpawnOptions{Session: "ir-oc", Cwd: dir, Program: prog, SystemPromptFile: prompt, Model: model})
	if err != nil {
		t.Fatal(err)
	}
	if agent.GetEnv(spec.Env, "IRIDIUM_AGENT") != "opencode" || !strings.Contains(agent.GetEnv(spec.Env, "OPENCODE_CONFIG_CONTENT"), filepath.ToSlash(prompt)) {
		t.Fatal("missing OpenCode role")
	}
	r.d.Attach(r.write, 1)
	r.answer(r.next("initialize"), "{\"protocolVersion\":1}")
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
