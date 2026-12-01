package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/forgia-labs/forgia/cmd/forgia/cmd"
)

func main() {
	os.Exit(run())
}

// run executes the CLI and returns the process exit code: the code of a typed
// cmd.ExitError, otherwise 1. Errors that were not already reported are
// printed to stderr.
func run() int {
	err := cmd.Execute()
	if err == nil {
		return 0
	}
	var ee *cmd.ExitError
	if errors.As(err, &ee) {
		if !ee.Reported && ee.Err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", ee.Err)
		}
		return ee.Code
	}
	fmt.Fprintf(os.Stderr, "Error: %v\n", err)
	return 1
}
