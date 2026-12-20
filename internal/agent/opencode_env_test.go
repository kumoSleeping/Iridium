package agent

import "testing"

func TestOpenCodeParentEnvironment(t *testing.T) {
	for _, clean := range []func([]string) []string{CleanEnv, ForeignEnv} {
		env := clean([]string{"OPENCODE_IRIDIUM_SESSION=outer", "OPENCODE_CONFIG_DIR=config"})
		if GetEnv(env, "OPENCODE_IRIDIUM_SESSION") != "" || GetEnv(env, "OPENCODE_CONFIG_DIR") != "config" {
			t.Fatal(env)
		}
	}
}
