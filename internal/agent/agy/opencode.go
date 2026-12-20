package agy

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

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
