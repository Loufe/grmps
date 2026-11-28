package write

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
)

// Exemption names a kind of send that --max-record-changes does not count.
// These constants, described in exemptions, are every exemption; Send refuses
// any other value.
type Exemption uint8

const (
	notExempt Exemption = iota
	RawAPI
	Settings
	NativeImport
	TreeMaintenance
	Undo
	MediaFile
	exemptionEnd
)

// exemptions describes each exemption for grmps help writes: changes to no
// records, server jobs whose record count the server decides, mutating api
// calls and the replacement of one media original.
var exemptions = [exemptionEnd]string{
	RawAPI:          "api calls",
	Settings:        "settings, user, tree and token writes",
	NativeImport:    "imports, restores, sync and media archive imports",
	TreeMaintenance: "tree repair and migrate",
	Undo:            "history undo",
	MediaFile:       "media replace",
}

// Exemptions describes every exemption, in order.
func Exemptions() []string { return slices.Clone(exemptions[RawAPI:]) }

// Change states what the sends of one workflow may change: records counted by
// a declaration this session accepted, or a named exemption, uncounted, which
// a fenced Change also carries. The zero Change is neither, so Send refuses it
// before anything is sent.
type Change struct {
	session *Session
	exempt  Exemption
	// fenced sends finish an operation behind the workflow's own native fence.
	fenced bool
	// left counts the sends a declaration still permits; nil for the others.
	left *int
}

// Declare accepts a workflow that may change up to count records and returns
// the Change its counted sends go under, which refuses any send after its
// count'th: a counted send changes at least one record, so more sends than
// declared records means the count is wrong. The declarations of one session
// together may not exceed --max-record-changes; one that would is refused
// here, before anything is sent. That count covers what the server changes
// for each send is the declaring workflow's computation, not checked here.
func (s *Session) Declare(count int) (Change, error) {
	if err := s.checkDeclaration(count); err != nil {
		return Change{}, err
	}
	s.declared += count
	return Change{session: s, left: &count}, nil
}

// checkDeclaration refuses a negative count, or one that would take the
// session's declarations past --max-record-changes. Earlier declarations may
// have sent, so a later refusal says only that its own writes were not sent.
func (s *Session) checkDeclaration(count int) error {
	if count < 0 {
		return errors.New("a write cannot declare a negative record count; it was not sent")
	}
	limit := s.limits.MaxRecordChanges
	if limit <= 0 || s.declared+count <= limit {
		return nil
	}
	if s.declared == 0 {
		return fault.InvalidInput(fmt.Errorf("this write may change up to %d records, exceeding --max-record-changes %d; no write sent; select fewer records", count, limit))
	}
	return fault.InvalidInput(fmt.Errorf("this write may change up to %d more records after %d already declared, exceeding --max-record-changes %d; these writes were not sent; select fewer records", count, s.declared, limit))
}

// covers refuses n sends under a declaration that permits fewer, before any is
// sent.
func (c Change) covers(n int) error {
	if c.left != nil && *c.left < n {
		return fmt.Errorf("%d writes exceed the %d left in their declaration; no write sent", n, *c.left)
	}
	return nil
}

// Exempt returns the Change for sends that --max-record-changes does not
// count. Any workflow may name any exemption: Send checks that it is one of
// the constants above, not that the request is of the kind it names.
func Exempt(exemption Exemption) Change {
	return Change{exempt: exemption}
}

// Fence publishes the workflow's own native fence while the session may start
// a mutation, and returns the Change for the sends that finish the operation
// behind it, which need only the held lock.
func (s *Session) Fence(exemption Exemption, publish func() error) (Change, error) {
	if err := s.Active(); err != nil {
		return Change{}, err
	}
	if err := publish(); err != nil {
		return Change{}, err
	}
	return Change{session: s, exempt: exemption, fenced: true}, nil
}

// Send sends one request that may change the tree or its settings through the
// session's Writer; in production only a Runtime keeps a Writer, to hand to
// its sessions. A fenced change needs only the held lock; any other needs
// a session that may start a mutation (see Held and Active). A failure is
// classified once, here: not sent, refused by the server, or possibly
// committed, which MayHaveCommitted reports.
func (s *Session) Send(ctx context.Context, change Change, request gramps.Request) (*gramps.Response, error) {
	if err := s.permit(change); err != nil {
		return nil, &sendError{state: notSent, err: err}
	}
	response, err := s.writer.Do(ctx, request)
	if err != nil {
		return response, &sendError{state: failureState(err), err: err}
	}
	return response, nil
}

// Sender returns Send bound to change, for code that takes its sender as a
// function.
func (s *Session) Sender(change Change) func(context.Context, gramps.Request) (*gramps.Response, error) {
	return func(ctx context.Context, request gramps.Request) (*gramps.Response, error) {
		return s.Send(ctx, change, request)
	}
}

// permit checks that change is counted by this session with a send left, or
// names an exemption, and that the session is live enough for it. A permitted
// counted send uses one of its declaration's sends, whatever its outcome.
func (s *Session) permit(change Change) error {
	switch {
	case change.left == nil && (change.exempt == notExempt || change.exempt >= exemptionEnd):
		return errors.New("write is neither counted against --max-record-changes nor a named exemption; no write sent")
	case change.session != nil && change.session != s:
		return errors.New("write was declared by another session; no write sent")
	case change.fenced:
		return s.Held()
	}
	if err := s.Active(); err != nil {
		return err
	}
	if err := change.covers(1); err != nil {
		return err
	}
	if change.left != nil {
		*change.left--
	}
	return nil
}

type sendState uint8

const (
	notSent sendState = iota + 1
	refused
	mayHaveCommitted
)

// sendError is a failed send with its classification. Its message and
// unwrapping are the underlying error's.
type sendError struct {
	state sendState
	err   error
}

func (e *sendError) Error() string { return e.err.Error() }
func (e *sendError) Unwrap() error { return e.err }

// failureState is the one rule for a failed request: a failure before dispatch
// sent nothing, a client error other than a request timeout was refused, and
// anything else may have committed.
func failureState(err error) sendState {
	var before *gramps.BeforeDispatchError
	if errors.As(err, &before) {
		return notSent
	}
	var apiErr *gramps.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 && apiErr.StatusCode != http.StatusRequestTimeout {
		return refused
	}
	return mayHaveCommitted
}
