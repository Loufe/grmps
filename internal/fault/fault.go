// Package fault classifies domain failures for exit codes and structured
// errors without inspecting their messages. It is a leaf package that every
// layer, including locks, jobs and backups, can use.
package fault

import "errors"

// Code identifies a domain failure without inspecting its message.
type Code string

const (
	ConflictCode        Code = "conflict"
	InvalidInputCode    Code = "invalid_input"
	AmbiguousCode       Code = "ambiguous"
	StaleReviewCode     Code = "stale_review"
	PendingMutationCode Code = "pending_mutation"
)

// Error preserves the original cause, including execution/recovery errors
// wrapped outside it. Ordinary error wrapping retains its category.
type Error struct {
	Code Code
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func classify(code Code, err error) error {
	if err == nil {
		return nil
	}
	var existing *Error
	if errors.As(err, &existing) {
		return err
	}
	return &Error{Code: code, Err: err}
}

func InvalidInput(err error) error    { return classify(InvalidInputCode, err) }
func Ambiguous(err error) error       { return classify(AmbiguousCode, err) }
func StaleReview(err error) error     { return classify(StaleReviewCode, err) }
func PendingMutation(err error) error { return classify(PendingMutationCode, err) }
func Conflict(err error) error        { return classify(ConflictCode, err) }
