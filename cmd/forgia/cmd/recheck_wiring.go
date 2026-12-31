package cmd

import (
	"context"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/steering"
)

// Steering selection of the CLI (FD-015 SDD-002). The selection is passed
// explicitly on every run: openSurface asks steeringFor for the view of the
// command context and hands it to newKit. Nothing here is a variable.

type steeringKey struct{}

// withSteering returns a context that carries view as the steering selection
// of the commands run under it. Tests inject a selection per run with it.
func withSteering(ctx context.Context, view contract.SteeringView) context.Context {
	return context.WithValue(ctx, steeringKey{}, view)
}

// steeringFor returns the steering selection of one command run: the view
// carried by ctx, otherwise the default.
func steeringFor(ctx context.Context) contract.SteeringView {
	if view, ok := ctx.Value(steeringKey{}).(contract.SteeringView); ok && view != nil {
		return view
	}
	return defaultSteering()
}

// defaultSteering reads the project selection through the package resolver.
// A vault without pins has no selected steering.
func defaultSteering() contract.SteeringView { return steering.View{} }
