// Package testcheck checks fallible fixture operations without obscuring their calls.
package testcheck

import "testing"

// Checker reports fixture failures to the test that owns them.
type Checker struct {
	t     testing.TB
	fatal bool
}

// Require stops the current test when a setup operation fails. Use it only from the test goroutine.
func Require(t testing.TB) Checker { return Checker{t: t, fatal: true} }

// Check reports a failure without stopping the calling goroutine, including HTTP handlers and cleanup functions.
func Check(t testing.TB) Checker { return Checker{t: t} }

// Error checks an operation that returns only an error.
func (c Checker) Error(err error) {
	c.t.Helper()
	if err == nil {
		return
	}
	if c.fatal {
		c.t.Fatal(err)
	}
	c.t.Error(err)
}

// Result checks an operation whose value is unneeded, such as a fixture write.
func (c Checker) Result(_ any, err error) {
	c.t.Helper()
	c.Error(err)
}
