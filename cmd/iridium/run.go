package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/kumoSleeping/iridium/internal/config"
)

// runFlags are the options of this computer's own Iridium (ir start, ir serve, iridium install).
type runFlags struct {
	config string
}

func (f *runFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.config, "config", config.DefaultPath(), "this computer's Iridium's config file")
}

// run is iridium serve: this computer's Iridium in this process, till a signal.
func run(args []string) int {
	var f runFlags
	fs := flag.NewFlagSet("iridium", flag.ContinueOnError)
	f.register(fs)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "iridium: %q is not an option\n\n%s", fs.Arg(0), usage)
		return 2
	}
	return serve(f.config)
}
