package fault

import (
	"fmt"
	"strings"
)

//go:generate go run ./gen

// TypeScript is the register as the web app reads it (web/src/api/faults.gen.ts).
func TypeScript() string {
	var b strings.Builder
	b.WriteString("// Generated from internal/fault by go generate ./internal/fault. Do not edit.\n\n")
	b.WriteString("/** Every cause the server answers a refusal with. told: its message says the cause itself and is\n *  shown as it is; any other has words here, code.<code> (faults.ts). */\nexport const FAULTS = {\n")
	for _, k := range All() {
		fmt.Fprintf(&b, "  /** %s */\n  %s: { told: %v },\n", k.Means, k.Code, k.Told)
	}
	b.WriteString("} as const;\n")
	return b.String()
}
