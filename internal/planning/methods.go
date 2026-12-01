package planning

import "fmt"

// Method is a planning method runnable from the shell, with the extra context
// inputs it receives (see ComposeContext).
type Method struct {
	Name         string
	Overview     bool // project overview files
	Architecture bool // architecture/contexts
}

// shellMethods is the single shell allowlist table. Every other embedded
// method is available only through an agent client (`forgia mcp serve`).
var shellMethods = []Method{
	{Name: "arch-init", Overview: true},
	{Name: "arch-update", Architecture: true},
	{Name: "fd-new", Architecture: true},
	{Name: "fd-review", Architecture: true},
	{Name: "fd-sdd", Architecture: true},
}

// ShellMethods returns the allowlisted methods in table order.
func ShellMethods() []Method { return append([]Method(nil), shellMethods...) }

// ShellMethodByName looks a method up in the allowlist.
func ShellMethodByName(name string) (Method, bool) {
	for _, m := range shellMethods {
		if m.Name == name {
			return m, true
		}
	}
	return Method{}, false
}

// Context returns the composition inputs of the method.
func (m Method) Context() MethodContext {
	return MethodContext{Name: m.Name, Overview: m.Overview, Architecture: m.Architecture}
}

// CheckShellMethod returns an error for a method that is not allowlisted.
func CheckShellMethod(name string) (Method, error) {
	m, ok := ShellMethodByName(name)
	if !ok {
		return Method{}, fmt.Errorf("method %q is not supported from the shell; use an agent client with `forgia mcp serve`", name)
	}
	return m, nil
}
