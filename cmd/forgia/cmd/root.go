package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:           "forgia",
	Short:         "Spec-driven development framework",
	Long:          "Forgia — spec-driven development framework. Forge specs into code.",
	SilenceUsage:  true,
	SilenceErrors: true,
}

// ExitError carries a process exit code out of a command. main exits with
// Code and, unless the failure was already reported to the user (Reported),
// prints Err to stderr. Any other error exits 1.
type ExitError struct {
	Code     int
	Err      error
	Reported bool
}

func (e *ExitError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("exit status %d", e.Code)
}

// Unwrap exposes the underlying error.
func (e *ExitError) Unwrap() error { return e.Err }

// Execute runs the root command.
func Execute() error {
	return rootCmd.Execute()
}
