package testcheck

import (
	"testing"
	"time"
)

// Receive waits for a fixture's signal or result. Call it from the test goroutine.
func Receive[T any](t testing.TB, ch <-chan T, activity string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", activity)
		var zero T
		return zero
	}
}
