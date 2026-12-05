package main

import (
	"fmt"
	"os"

	"github.com/r404r/mygo7z/internal/ui"
)

const usage = "Usage: mygo7z [--open <archive> | --extract-to <dir> <archive>]"

func main() {
	if _, err := parseArgs(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}

	if err := ui.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
