// Command gen writes the register for the web app (go generate ./internal/fault).
package main

import (
	"log"
	"os"

	"github.com/kumoSleeping/iridium/internal/fault"
)

func main() {
	if err := os.WriteFile("../../web/src/api/faults.gen.ts", []byte(fault.TypeScript()), 0o644); err != nil {
		log.Fatal(err)
	}
}
