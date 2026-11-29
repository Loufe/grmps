// Package settings changes native tree settings through reviewed write plans:
// administration, bookmarks, saved filters, name formats and surname groups,
// researcher metadata, and calendar and device sync tokens. Each workflow previews a plan,
// rechecks it under the shared write lock and verifies the stored result.
package settings

import (
	"context"
	"errors"
	"io"
	"reflect"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// settingsApply is one native settings mutation, dispatched once its fresh
// review matched. A setting names its requests and, where the response cannot
// show the change, how to read it back and what must then be stored;
// applySettings compares and reports.
type settingsApply struct {
	// Requests are sent in order and never retried.
	Requests []gramps.Request
	// Explain optionally rewrites a dispatch error for the user; whether the
	// write may have committed is decided from the original error.
	Explain func(error) error
	// Read consumes the final response or, for a cited server gap, reads the
	// change back. It returns what must equal Want: the stored state or the
	// result of the setting's own check. A check that names what differs
	// returns it as its error; Differs reports the rest. A write without Read
	// trusts its response. Read runs under a bounded context ignoring caller
	// cancellation.
	Read    func(ctx context.Context, response *gramps.Response) (any, error)
	Want    any
	Differs string
	// Affected are the receipts of the verified change, Value and Diff its
	// report. Value is the setting's document, a pointer when Read completes it
	// with what the server assigned.
	Affected []planmodel.Record
	Value    output.Text
	Diff     []planmodel.RecordDiff
	// Recovery and Details tell the user what to inspect and what was
	// intended once the write may have changed state.
	Recovery string
	Details  output.Text
}

// applySettings dispatches a settings mutation and verifies it. A failure of
// the first request that cannot have committed is reported as unchanged;
// every later or possibly committed failure is uncertain.
func applySettings(ctx context.Context, session *write.Session, apply *settingsApply) (write.Result, error) {
	var response *gramps.Response
	for sent, request := range apply.Requests {
		var err error
		response, err = session.Send(ctx, write.Exempt(write.Settings), request)
		if err == nil {
			continue
		}
		possible := sent > 0 || write.MayHaveCommitted(err)
		if apply.Explain != nil {
			err = apply.Explain(err)
		}
		if possible {
			return apply.uncertain(sent, err)
		}
		return write.Result{}, write.Rejected(err)
	}
	if apply.Read != nil {
		ctx, cancel := write.VerificationContext(ctx)
		defer cancel()
		stored, err := apply.Read(ctx, response)
		if err == nil && !reflect.DeepEqual(stored, apply.Want) {
			err = errors.New(apply.Differs)
		}
		if err != nil {
			return apply.uncertain(len(apply.Requests), err)
		}
	}
	for i := range apply.Affected {
		apply.Affected[i].Verified = true
	}
	outcome := planmodel.Outcome{Outcome: apply.Affected[0].Outcome, Affected: apply.Affected, Verified: true}
	return apply.result(outcome)
}

// uncertain reports a write that may have changed state after sent requests
// completed. A change sent as one request is uncertain as a whole; among
// several, the receipts of completed requests keep their outcome.
func (apply *settingsApply) uncertain(sent int, err error) (write.Result, error) {
	if len(apply.Requests) == 1 {
		sent = 0
	}
	for i := sent; i < len(apply.Affected); i++ {
		apply.Affected[i].Outcome = planmodel.Uncertain
	}
	outcome := planmodel.Outcome{Outcome: planmodel.Uncertain, Affected: apply.Affected, Recovery: []string{apply.Recovery}}
	return write.Result{Value: apply.Value, Outcome: outcome}, &write.OutcomeError{Result: outcome, Details: apply.Details, Err: err}
}

// settingIntent is what a settings write that may have changed state meant to store, after the setting it names.
type settingIntent struct {
	Kind      string `json:"kind,omitempty"`
	Target    string `json:"target,omitempty"`
	Tree      string `json:"tree,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name,omitempty"`
	Handle    string `json:"handle,omitempty"`
	Intended  any    `json:"intended"`
}

func (r settingIntent) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Intended change:", r.Kind, r.Target, r.Namespace, r.Name)
	p.Fields(output.Field("Tree", r.Tree))
	return p.Err()
}

// result reports the setting's value, which --result record also prints without the outcome as the stored setting or the server's response.
// Each diff's action is its receipt's outcome.
func (apply *settingsApply) result(outcome planmodel.Outcome) (write.Result, error) {
	for i := range apply.Diff {
		apply.Diff[i].Action = string(apply.Affected[min(i, len(apply.Affected)-1)].Outcome)
	}
	result := write.Result{Value: apply.Value, Diff: apply.Diff, Outcome: outcome}
	var err error
	if result.Record, err = resource.ObjectOf(apply.Value); err != nil {
		return result, &write.OutcomeError{Result: outcome, Diff: apply.Diff, Err: err}
	}
	return result, nil
}

// credential is the private file a created one-time credential is written to and whether it holds the credential.
type credential struct {
	Saved  bool   `json:"credential_saved"`
	Output string `json:"credential_output,omitempty"`
}

// createCredential stores the one-time credential that create writes to a new
// private file at kept.Output. The file is kept once create marks the
// credential saved, even when later readback fails; lost is the recovery for
// a credential the server issued but the file could not keep.
func createCredential(kept *credential, lost string, create func(io.Writer) (write.Result, error)) (write.Result, error) {
	var result write.Result
	var executionErr error
	fileErr := atomicfile.Claim(kept.Output, func(destination io.Writer) error {
		result, executionErr = create(destination)
		if kept.Saved {
			return nil
		}
		return executionErr
	})
	if fileErr != nil && kept.Saved {
		kept.Saved = false
		result.Outcome.Recovery = append(result.Outcome.Recovery, lost)
		return result, &write.OutcomeError{Result: result.Outcome, Details: result.Value, Err: errors.Join(executionErr, fileErr)}
	}
	if fileErr != nil {
		return result, fileErr
	}
	return result, executionErr
}
