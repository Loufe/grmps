package gramps

// SessionError identifies missing or unusable local credentials separately from
// transport failures. API authentication failures retain their HTTP status.
type SessionError struct {
	Message string
}

func (e *SessionError) Error() string { return e.Message }

// NoSession is the SessionError message for a run without credentials.
const NoSession = "no login session; run auth login, set GRAMPS_USERNAME and GRAMPS_PASSWORD, or set GRAMPS_TOKEN"

// PermissionError identifies an operation the active token does not permit,
// refused before any request the server would forbid.
type PermissionError struct {
	Message string
}

func (e *PermissionError) Error() string { return e.Message }
