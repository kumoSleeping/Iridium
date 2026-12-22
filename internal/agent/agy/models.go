package agy

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/agent"
)

type modelsOut struct {
	Status  string `json:"status"`
	Error   string `json:"error"`
	Command struct {
		Name string `json:"name"`
		Data struct {
			Models []struct {
				ID    string `json:"id"`
				Label string `json:"label"`
			} `json:"models"`
		} `json:"data"`
	} `json:"command"`
}

// DirectModels asks `agy --output-format json models` independently of a session: no ACP server
// and no conversation file on disk.
func DirectModels(ctx context.Context, o agent.SpawnOptions) ([]agent.Model, []string, error) {
	env := agent.ForeignEnv(o.Env)
	env = agent.SetEnv(env, "AGY_CLI_DISABLE_AUTO_UPDATE", "1")
	argv, err := o.Command("agy", env)
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, argv[0], append(argv[1:len(argv):len(argv)], "--output-format", "json", "models")...)
	cmd.Dir, cmd.Env = os.TempDir(), env
	cmd.WaitDelay = 2 * time.Second
	noWindow(cmd)
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if err != nil {
		if len(out) > 0 {
			if models, efforts, parseErr := parseDirectModels(out); parseErr != nil && errors.Is(parseErr, ErrSignedOut) {
				return models, efforts, parseErr
			}
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) && strings.Contains(strings.ToLower(string(ee.Stderr)), "auth") {
			return nil, nil, ErrSignedOut
		}
		return nil, nil, fmt.Errorf("agy: models: %w", err)
	}
	return parseDirectModels(out)
}

func parseDirectModels(raw []byte) ([]agent.Model, []string, error) {
	var m modelsOut
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil, fmt.Errorf("agy: models: %w", err)
	}
	if m.Status != "" && !strings.EqualFold(m.Status, "SUCCESS") {
		if strings.Contains(strings.ToLower(m.Error), "auth") {
			return nil, nil, ErrSignedOut
		}
		return nil, nil, fmt.Errorf("agy: models: %s", cmp.Or(m.Error, m.Status))
	}
	if m.Command.Name != "models" || len(m.Command.Data.Models) == 0 {
		return nil, nil, errors.New("agy: models: no models")
	}
	opts := make([]configOpt, 0, len(m.Command.Data.Models))
	for _, x := range m.Command.Data.Models {
		if x.ID == "" {
			continue
		}
		opts = append(opts, configOpt{Value: x.ID, Name: cmp.Or(x.Label, x.ID)})
	}
	models, efforts := modelsFromOptions(opts, "")
	if len(models) == 0 {
		return nil, nil, errors.New("agy: models: no models")
	}
	return models, efforts, nil
}

func splitEffortOption(id string) (base, level string, ok bool) {
	if i := strings.LastIndexByte(id, '-'); i > 0 && slices.Contains(Efforts, id[i+1:]) {
		return id[:i], id[i+1:], true
	}
	return id, "", false
}

func stripEffortLabel(label, level string) string {
	suffix := " (" + level + ")"
	if len(label) >= len(suffix) && strings.EqualFold(label[len(label)-len(suffix):], suffix) {
		return strings.TrimSpace(label[:len(label)-len(suffix)])
	}
	return label
}

// familyOptions groups flat variant options ("gemini-4-neon-high", "Gemini Neon (High)") into the
// same base model options agy ACP exposes in configOptions[id="model"]. A base with only a single
// `-<effort>` variant and no bare base entry (e.g. "gpt-oss-120b-medium") stays a standalone
// no-effort model, matching agy ACP.
func familyOptions(opts []configOpt) []configOpt {
	bare := make(map[string]bool, len(opts))
	levels := make(map[string][]string, len(opts))
	for _, opt := range opts {
		if base, lvl, ok := splitEffortOption(opt.Value); ok {
			if !slices.Contains(levels[base], lvl) {
				levels[base] = append(levels[base], lvl)
			}
		} else {
			bare[opt.Value] = true
		}
	}
	seen := make(map[string]bool, len(opts))
	var families []configOpt
	for _, opt := range opts {
		if base, lvl, ok := splitEffortOption(opt.Value); ok && (len(levels[base]) >= 2 || bare[base]) {
			if !seen[base] {
				seen[base] = true
				families = append(families, configOpt{Value: base, Name: stripEffortLabel(cmp.Or(opt.Name, opt.Value), lvl)})
			}
			continue
		}
		if !seen[opt.Value] {
			seen[opt.Value] = true
			families = append(families, configOpt{Value: opt.Value, Name: cmp.Or(opt.Name, opt.Value)})
		}
	}
	return families
}

// modelsFromOptions groups raw agy model entries into model families with their supported thinking
// levels, matching Driver.learnLocked's ACP catalog.
func modelsFromOptions(opts []configOpt, current string) ([]agent.Model, []string) {
	return modelsFromCatalog(familyOptions(opts), opts, current)
}

func modelsFromCatalog(families, opts []configOpt, current string) ([]agent.Model, []string) {
	if len(families) == 0 || len(opts) == 0 {
		return nil, nil
	}
	def := ""
	out := make([]agent.Model, 0, len(families))
	for _, opt := range families {
		m := agent.Model{Value: opt.Value, Name: cmp.Or(opt.Name, opt.Value)}
		for _, a := range opts {
			if lvl, ok := strings.CutPrefix(a.Value, opt.Value+"-"); ok && slices.Contains(Efforts, lvl) {
				if !slices.Contains(m.Efforts, lvl) {
					m.Efforts = append(m.Efforts, lvl)
				}
				if current != "" && a.Value == current {
					def = opt.Value
				}
			} else if current != "" && a.Value == opt.Value && a.Value == current {
				def = opt.Value
			}
		}
		slices.SortFunc(m.Efforts, func(a, b string) int { return slices.Index(Efforts, a) - slices.Index(Efforts, b) })
		m.NoEffort = len(m.Efforts) == 0
		out = append(out, m)
	}
	// Iridium's default, where agy has it, in place of agy's own.
	if slices.ContainsFunc(out, func(m agent.Model) bool { return m.Value == DefaultModel }) {
		def = DefaultModel
	}
	for i := range out {
		out[i].Default = def != "" && out[i].Value == def
	}
	return out, slices.Clone(Efforts)
}
