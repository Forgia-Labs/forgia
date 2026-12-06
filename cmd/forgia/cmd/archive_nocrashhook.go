//go:build !(fd012crash && unix)

package cmd

import "github.com/forgia-labs/forgia/internal/archive"

// archiveStepHook is nil in every build without the fd012crash tag.
func archiveStepHook() archive.StepHook { return nil }
