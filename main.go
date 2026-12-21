package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	var cmd func([]string) error
	switch os.Args[1] {
	case "enroll":
		cmd = runEnroll
	case "run":
		cmd = runRun
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}

	if err := cmd(os.Args[2:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `Usage: glpi-agent-go <command> [options]

Commands:
  enroll    Enroll this device on a GLPI server
  run       Fetch the tasks to run from the GLPI server

Run 'glpi-agent-go <command> -h' for command options.`)
}
