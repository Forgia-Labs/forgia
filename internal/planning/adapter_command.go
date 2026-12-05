package planning

// commandArgs returns the argv (without the command) of the command adapter:
// the profile args with placeholders substituted, one argv entry per element.
func commandArgs(p Profile, mcpConfigPath, projectRoot string) []string {
	return SubstituteArgs(p.Args, p.Model, mcpConfigPath, projectRoot)
}
