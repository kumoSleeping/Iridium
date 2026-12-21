package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/kumoSleeping/iridium/internal/agent"
)

func supportsSteering(raw json.RawMessage) bool {
	var init struct {
		Meta struct {
			Steering struct{ Supported bool } `json:"steering"`
		} `json:"_meta"`
	}
	return json.Unmarshal(raw, &init) == nil && init.Meta.Steering.Supported
}

func steeringOutcome(raw json.RawMessage) string {
	var ack struct {
		Outcome string `json:"outcome"`
	}
	if json.Unmarshal(raw, &ack) != nil {
		return ""
	}
	return ack.Outcome
}

// TrySteer uses OpenCode's negotiated extension. A second session/prompt
// would be rejected while the original prompt is outstanding. An error
// means delivery is uncertain, so automatic resubmission is unsafe.
func (d *Driver) TrySteer(ctx context.Context, m agent.Message) (bool, error) {
	if m.ID == "" || len(m.Images) > 0 || ctx.Err() != nil {
		return false, nil
	}
	text := m.Text.String()
	d.mu.Lock()
	if !d.steering || d.session == "" || d.state != agent.Running || len(d.outstanding) == 0 || d.steerInput.id != "" {
		d.mu.Unlock()
		return false, nil
	}
	d.steerInput = joinedPrompt{id: m.ID, text: text}
	wait, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	raw, err := d.callLocked(wait, m.ID, "_session/steering", map[string]any{"sessionId": d.session, "prompt": []map[string]string{{"type": "text", "text": text}}})
	d.mu.Lock()
	if d.steerInput.id == m.ID {
		d.steerInput = joinedPrompt{}
	}
	d.mu.Unlock()
	var refused *rpcError
	if errors.As(err, &refused) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	switch steeringOutcome(raw) {
	case "injected":
		return true, nil
	case "noRunningTurn", "promptRequired":
		return false, nil
	default:
		return false, errors.New("opencode: unrecognized steering acknowledgement")
	}
}

// OpenCodeModes are the built-in primary agents selectable via ACP.
var OpenCodeModes = []string{"build", "plan"}

func (d *Driver) program() string {
	if d.openCode {
		return "opencode"
	}
	return "agy"
}

func (d *Driver) modes() []string {
	if d.openCode {
		return OpenCodeModes
	}
	return Modes
}

func (d *Driver) splitModel(value string) (string, string) {
	if d.openCode {
		return value, ""
	}
	return SplitEffort(value)
}

// OpenCode's model IDs are opaque, even those ending in a colon and a level.
func (o *opened) openCodeCatalog() []agent.Model {
	var models []agent.Model
	if mo := o.option("model"); mo != nil {
		for _, opt := range mo.Options {
			models = append(models, agent.Model{Value: opt.Value, Name: opt.Name, Default: opt.Value == mo.Current, NoEffort: true})
		}
	}
	return models
}

// Pass the session's role and Iridium instructions only to this ACP process.
// Its working directory may differ from the daemon's.
func openCodeInstructions(env []string, path string) ([]string, error) {
	if path == "" {
		return env, nil
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("opencode: expected a regular instructions file: %s", path)
	}
	if info.Size() == 0 {
		return env, nil
	}
	const key = "OPENCODE_CONFIG_CONTENT"
	cfg := map[string]json.RawMessage{}
	if raw := agent.GetEnv(env, key); raw != "" {
		if json.Unmarshal([]byte(raw), &cfg) != nil || cfg == nil {
			return nil, fmt.Errorf("opencode: invalid %s", key)
		}
	}
	var files []string
	if raw := cfg["instructions"]; raw != nil {
		// A null element decodes to an empty string; neither is a file name.
		if json.Unmarshal(raw, &files) != nil || files == nil || slices.Contains(files, "") {
			return nil, fmt.Errorf("opencode: instructions must be an array of file names")
		}
	}
	cfg["instructions"], _ = json.Marshal(append(files, filepath.ToSlash(path)))
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	return agent.SetEnv(env, key, string(data)), nil
}
