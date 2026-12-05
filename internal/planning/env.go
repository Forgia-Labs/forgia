package planning

import "strings"

// Process environment modes reported in Result.ProcessEnv.
const (
	EnvStripped  = "stripped"
	EnvInherited = "inherited"
)

// providerEnvNames are provider credential/routing variables removed from the
// child environment besides every ANTHROPIC_* variable.
var providerEnvNames = map[string]bool{
	"CLAUDE_CODE_USE_BEDROCK":  true,
	"CLAUDE_CODE_USE_VERTEX":   true,
	"CLAUDE_CODE_USE_FOUNDRY":  true,
	"AWS_BEARER_TOKEN_BEDROCK": true,
}

func isProviderEnv(name string) bool {
	up := strings.ToUpper(name)
	return strings.HasPrefix(up, "ANTHROPIC_") || providerEnvNames[up]
}

// ChildEnv returns the environment of the harness process: the parent's
// environment minus provider credential and routing variables, unless inherit
// is set. The second result is the reported mode.
func ChildEnv(parent []string, inherit bool) ([]string, string) {
	if inherit {
		return append([]string(nil), parent...), EnvInherited
	}
	out := make([]string, 0, len(parent))
	for _, kv := range parent {
		name, _, _ := strings.Cut(kv, "=")
		if isProviderEnv(name) {
			continue
		}
		out = append(out, kv)
	}
	return out, EnvStripped
}
