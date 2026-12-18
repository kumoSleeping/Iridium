// Command icu is a standalone pure-Go visual computer-use CLI and MCP server.
//
// Install:
//
//	go install github.com/kumoSleeping/iridium/cmd/icu@latest
//
// Run as an MCP stdio server:
//
//	icu mcp
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	icucli "github.com/kumoSleeping/iridium/icu/cli"
	icumcp "github.com/kumoSleeping/iridium/icu/mcp"
)

func init() {
	if runtime.GOOS == "darwin" {
		runtime.LockOSThread()
	}
}

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "mcp" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		srv := &icumcp.Server{}
		if err := srv.Serve(ctx, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "icu mcp: %v\n", err)
			os.Exit(1)
		}
		return
	}
	os.Exit(icucli.Main(args))
}
