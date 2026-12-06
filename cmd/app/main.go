package main

import (
	"fmt"
	"os"

	"github.com/r404r/mygo7z/internal/ui"
)

const usage = "Usage: mygo7z [--open <archive> | --extract-to <dir> <archive>]"

func main() {
	options, err := parseArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}

	if err := ui.Run(ui.Launch{Archive: options.archive, ExtractDir: options.extractDir}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
