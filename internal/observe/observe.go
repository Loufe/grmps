// Package observe carries optional diagnostic events through a command context.
// Callbacks report activity without owning transport, records or execution.
package observe

import (
	"context"
	"time"
)

type Event struct {
	Current, Total int
	Final          bool
	Phase          string

	Kind    string
	Message string
	Elapsed time.Duration
}

// RecordCreation counts records submitted in one typed creation, before any HTTP retries.
const RecordCreation = "record_creation"

type key struct{}

func With(ctx context.Context, callback func(Event)) context.Context {
	return context.WithValue(ctx, key{}, callback)
}

func Emit(ctx context.Context, event Event) {
	if callback, ok := ctx.Value(key{}).(func(Event)); ok {
		callback(event)
	}
}

// StartPhase records workflow time only when diagnostics are enabled. The
// reporter aggregates repeated phases rather than printing every progress save.
func StartPhase(ctx context.Context, phase string) func() {
	callback, ok := ctx.Value(key{}).(func(Event))
	if !ok {
		return func() {}
	}
	callback(Event{Kind: "phase", Message: phase, Phase: phase})
	started := time.Now()
	return func() { callback(Event{Kind: "timing", Message: phase, Elapsed: time.Since(started)}) }
}

func WithoutProgress(ctx context.Context) context.Context {
	if _, ok := ctx.Value(key{}).(func(Event)); !ok {
		return ctx
	}
	return With(ctx, func(event Event) {
		if event.Kind != "progress" {
			Emit(ctx, event)
		}
	})
}
