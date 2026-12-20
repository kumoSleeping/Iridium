package agy

import (
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/kumoSleeping/iridium/internal/agent"
)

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

// Pass the session's role and Iridium instructions only to this ACP process.
func openCodeInstructions(env []string, path string) ([]string, error) {
	const key = "OPENCODE_CONFIG_CONTENT"
	cfg := map[string]json.RawMessage{}
	if raw := agent.GetEnv(env, key); raw != "" {
		if json.Unmarshal([]byte(raw), &cfg) != nil || cfg == nil {
			return nil, fmt.Errorf("opencode: invalid %s", key)
		}
	}
	var files []string
	if raw := cfg["instructions"]; raw != nil {
		if err := json.Unmarshal(raw, &files); err != nil {
			return nil, fmt.Errorf("opencode: instructions: %w", err)
		}
	}
	cfg["instructions"], _ = json.Marshal(append(files, filepath.ToSlash(path)))
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	return agent.SetEnv(env, key, string(data)), nil
}
