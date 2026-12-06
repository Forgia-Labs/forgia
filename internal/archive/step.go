package archive

// StepHook is called after the durable effect a step point names. A non-nil
// error makes the operation return it immediately with no further effect and
// no cleanup (a simulated crash).
type StepHook interface{ Step(point string) error }

// StepFunc adapts a function to StepHook.
type StepFunc func(point string) error

// Step implements StepHook.
func (f StepFunc) Step(point string) error { return f(point) }

func (k Kit) step(point string) error {
	if k.Step == nil {
		return nil
	}
	return k.Step.Step(point)
}
