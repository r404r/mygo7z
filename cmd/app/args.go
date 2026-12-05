package main

import "errors"

type launchOptions struct {
	archive    string
	extractDir string
}

func parseArgs(args []string) (launchOptions, error) {
	if len(args) == 0 {
		return launchOptions{}, nil
	}

	switch args[0] {
	case "--open":
		if len(args) != 2 || args[1] == "" {
			return launchOptions{}, errors.New("--open requires one archive path")
		}
		return launchOptions{archive: args[1]}, nil
	case "--extract-to":
		if len(args) != 3 || args[1] == "" || args[2] == "" {
			return launchOptions{}, errors.New("--extract-to requires a directory and an archive path")
		}
		return launchOptions{extractDir: args[1], archive: args[2]}, nil
	default:
		return launchOptions{}, errors.New("unrecognized arguments")
	}
}
