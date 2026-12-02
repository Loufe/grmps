package job

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
)

type NativeOptions struct {
	Wait                  bool
	MaxWait, PollInterval time.Duration
}

// OperationResult retains completion and recovery details, including on error.
// Complete remains false when a SUCCESS job lacks its required result.
type OperationResult struct {
	JobID string
	State State
	// Lost reports a FAILURE job the server abandoned; it may have committed.
	Lost       bool
	Complete   bool
	Result     any
	omitResult bool // An empty HTTP response has no result in its report.
}

// Report is a native operation as a document reports it: the job once the server named one, its last state, whether it completed and, once it did, the server's result. Result is absent after an empty HTTP response and null for a null result.
type Report struct {
	JobID    string `json:"job_id,omitempty"`
	State    State  `json:"state,omitempty"`
	Complete bool   `json:"complete"`
	Result   *any   `json:"result,omitempty"`
}

// Report returns the operation's report, or nil for a nil result.
func (r *OperationResult) Report() *Report {
	if r == nil {
		return nil
	}
	report := &Report{JobID: r.JobID, State: r.State, Complete: r.Complete}
	if r.Complete && !r.omitResult {
		result := r.Result
		report.Result = &result
	}
	return report
}

// Send dispatches one request that starts a native job.
type Send func(context.Context, gramps.Request) (*gramps.Response, error)

// NativeOperation starts the native job at path through send, which is a
// write session's Send for a job that changes the tree, and observes it
// through client.
func NativeOperation(ctx context.Context, client *gramps.Client, send Send, path string, query url.Values, options NativeOptions, emptySuccess bool) (*OperationResult, error) {
	if err := options.Validate(); err != nil {
		return nil, err
	}
	dispatch, cancel := context.WithTimeout(ctx, options.MaxWait)
	request := gramps.Request{Method: "POST", Path: path, Query: query}
	response, err := send(dispatch, request)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("native operation %s failed; inspect server-job list before repeating if dispatch was uncertain: %w", path, err)
	}
	result := &OperationResult{}
	if len(response.Body) == 0 && emptySuccess {
		result.Complete, result.State, result.omitResult = true, Success, true
		return result, nil
	}
	parsed, err := ParseNativeResponse(request, response.Body)
	if err != nil {
		return result, err
	}
	if !parsed.Complete {
		result.JobID, result.State = parsed.JobID, Pending
		if !options.Wait {
			return result, nil
		}
		parsed, err = (Runtime{Client: client, PollInterval: options.PollInterval}).Await(ctx, parsed, options.MaxWait)
		result.State, result.Lost = parsed.State(), parsed.Lost()
		if err != nil {
			return result, err
		}
	}
	if parsed.Result == nil && !emptySuccess {
		if result.JobID != "" {
			return result, errors.New("native job completed without a result; inspect with " + output.Command("server-job get", nil, result.JobID))
		}
		return result, errors.New("native operation completed without a result; inspect native jobs before repeating")
	}
	result.Complete, result.State, result.Result = true, Success, parsed.Result
	return result, nil
}
