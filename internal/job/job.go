// Package job runs and observes native Gramps Web background jobs and downloads
// their results. It never restarts or cancels work.
package job

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/output"
)

// State is a native Celery task state.
type State string

const (
	// Pending is an unknown or queued task, including one never dispatched.
	Pending State = "PENDING"
	// Success, Failure and Revoked are the terminal states.
	Success State = "SUCCESS"
	Failure State = "FAILURE"
	Revoked State = "REVOKED"
)

// Terminal reports a task the server has finished, successfully or not.
func (s State) Terminal() bool {
	return s == Success || s == Failure || s == Revoked
}

type Status struct {
	Record map[string]any
	JSON   []byte
}

// State is the native job state; it is empty before the first observation.
func (s Status) State() State { return State(text(s.Record, "state")) }

// Info is the native job's progress or failure detail.
func (s Status) Info() string { return text(s.Record, "info") }

// Lost reports a job the server reports as FAILURE because it abandoned the
// task after it stopped responding, which may have committed before that or
// even after (util/task_state.py:132-161,289-309).
func (s Status) Lost() bool { return lost(s.Record) }

func lost(record map[string]any) bool { return text(record, "status") == "lost" }

// readOnlyTasks are the server jobs grmps observes that never change the tree,
// by the name a status reports, which is Celery's default name for each
// unnamed shared_task in api/tasks.py:342,370,659,688,718,801,835 (the module
// path and function name, recorded at api/tasks.py:153): a lost one of these
// was only abandoned, while any other may have written. They classify a job
// observed by ID; Await also knows whether the request that queued its job
// was read only. import_file and restore_backup are absent because a dry run
// carries the same name as a real import or restore.
var readOnlyTasks = map[string]bool{
	"gramps_webapi.api.tasks.search_reindex_full":        true,
	"gramps_webapi.api.tasks.search_reindex_incremental": true,
	"gramps_webapi.api.tasks.export_db":                  true,
	"gramps_webapi.api.tasks.generate_report":            true,
	"gramps_webapi.api.tasks.export_media":               true,
	"gramps_webapi.api.tasks.media_ocr":                  true,
	"gramps_webapi.api.tasks.verify_database":            true,
}

func text(record map[string]any, key string) string {
	value, _ := record[key].(string)
	return value
}

// maxInfo bounds the server's job information quoted in an error, in runes.
const maxInfo = 300

// shorten collapses whitespace and truncates text to maxInfo runes.
func shorten(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > maxInfo {
		return string(runes[:maxInfo-1]) + "…"
	}
	return text
}

type Runtime struct {
	Client       *gramps.Client
	PollInterval time.Duration // Zero uses the two-second default.
	// OnStatus runs for each validated observation, before progress reporting
	// or another poll. An error stops observation and retains the last status.
	OnStatus func(Status) error
	// readOnly marks a job Await observes for a read-only request.
	readOnly bool
}

func (r Runtime) Get(ctx context.Context, id string) (Status, error) {
	if err := ValidateID(id); err != nil {
		return Status{}, err
	}
	response, err := r.Client.Get(ctx, "tasks/"+url.PathEscape(id), nil)
	if err != nil {
		return Status{}, err
	}
	var record map[string]any
	if err := jsoninput.DecodeStrict(response.Body, &record); err != nil || record == nil {
		return Status{}, errors.New("expected a JSON job status")
	}
	if record["task_id"] == nil {
		return Status{}, fmt.Errorf("no background job with ID %q", id)
	}
	_, idOK := record["task_id"].(string)
	state, stateOK := record["state"].(string)
	if !idOK || !stateOK || state == "" {
		return Status{}, errors.New("job status has a non-string ID or no state")
	}
	return Status{Record: record, JSON: response.Body}, nil
}

// Wait polls until the job finishes or limit expires. Transient status-request
// failures are retried at the poll interval within the same limit.
func (r Runtime) Wait(ctx context.Context, id string, limit time.Duration) (Status, error) {
	interval := r.PollInterval
	if interval == 0 {
		interval = 2 * time.Second
	}
	if err := ValidateLimits(limit, interval); err != nil {
		return Status{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var last Status
	var failed error
	waitError := func(err error) error {
		if cause := ctx.Err(); cause != nil {
			if !errors.Is(err, cause) {
				err = errors.Join(cause, err)
			}
			if failed != nil {
				err = fmt.Errorf("%w; the last status poll failed: %w", err, failed)
			}
		}
		return fmt.Errorf("waiting for job %s stopped; check later with %s: %w", id, output.Command("server-job get", nil, id), err)
	}
	for {
		status, err := r.Get(ctx, id)
		switch {
		case err != nil && !transientPoll(ctx, err):
			return last, waitError(err)
		case err != nil:
			failed = err
			observe.Emit(ctx, observe.Event{Kind: "progress", Message: fmt.Sprintf("Job %s: status poll failed; retrying: %v", id, err)})
		default:
			failed = nil
			done, err := r.observe(ctx, id, &last, status)
			if done {
				return last, err
			}
			if err != nil {
				return last, waitError(err)
			}
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return last, waitError(ctx.Err())
		case <-timer.C:
		}
	}
}

// Await waits for a queued response's job and takes its native result_object,
// which may be absent or null; callers decide whether they require a result.
// A complete response returns unchanged. Errors retain the last job status.
func (r Runtime) Await(ctx context.Context, response NativeResponse, limit time.Duration) (NativeResponse, error) {
	if response.Complete {
		return response, nil
	}
	r.readOnly = response.readOnly
	status, err := r.Wait(ctx, response.JobID, limit)
	response.JobStatus = status.Record
	if err != nil {
		return response, err
	}
	response.Result, response.Complete = status.Record["result_object"], true
	return response, nil
}

// observe records a validated status and reports whether the job finished.
func (r Runtime) observe(ctx context.Context, id string, last *Status, status Status) (bool, error) {
	previous := *last
	*last = status
	if r.OnStatus != nil {
		if err := r.OnStatus(status); err != nil {
			return false, err
		}
	}
	if previous.Record == nil || previous.State() != status.State() {
		observe.Emit(ctx, observe.Event{Kind: "progress", Message: fmt.Sprintf("Job %s: %s", id, status.State())})
	}
	switch state := status.State(); {
	case state == Success:
		return true, nil
	case status.Lost() && (r.readOnly || readOnlyTasks[text(status.Record, "name")]):
		return true, fmt.Errorf("job %s was abandoned after it stopped responding: %s", id, shorten(status.Info()))
	case status.Lost():
		return true, fmt.Errorf("job %s was abandoned after it stopped responding and may have changed the tree: %s", id, shorten(status.Info()))
	case state == Failure, state == Revoked:
		return true, fmt.Errorf("job %s ended in state %s: %s", id, state, shorten(status.Info()))
	}
	return false, nil
}

// transientPoll reports a status-request failure worth repeating: transport
// failures, including per-request timeouts, and rate-limit or gateway
// responses. Caller cancellation and the wait deadline are never transient.
func transientPoll(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	var apiErr *gramps.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		return false
	}
	var requestErr *gramps.RequestError
	return errors.As(err, &requestErr)
}

func ResultObject(value any) (map[string]any, error) {
	if object := nativeObject(value); object != nil {
		return object, nil
	}
	return nil, errors.New("job did not return a result object")
}

// ResultRequest returns the download of a job result, permitting only native
// artifact-download routes on the current API. Result URLs cannot redirect
// credentials or name arbitrary record endpoints.
func ResultRequest(value any) (gramps.Request, error) {
	result, err := ResultObject(value)
	if err != nil {
		return gramps.Request{}, err
	}
	u, err := url.Parse(text(result, "url"))
	if err != nil || u.Scheme != "" || u.Host != "" || u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(u.Path, "/api/") || path.Clean(u.Path) != u.Path {
		return gramps.Request{}, errors.New("job result must contain a native API artifact URL")
	}
	// A clean path has no empty, "." or ".." segments.
	parts := strings.Split(strings.TrimPrefix(u.Path, "/api/"), "/")
	archive := len(parts) == 3 && parts[0] == "media" && parts[1] == "archive"
	processed := len(parts) == 5 && (parts[0] == "reports" || parts[0] == "exporters") && parts[2] == "file" && parts[3] == "processed"
	if !archive && !processed || strings.Contains(u.Path, "\\") {
		return gramps.Request{}, errors.New("job result URL is not a supported artifact endpoint")
	}
	// Only the media archive redirects to storage.
	return gramps.Request{Method: "GET", Path: strings.TrimPrefix(u.EscapedPath(), "/api/"), FollowRedirect: archive}, nil
}

// Download describes a job artifact copied by DownloadResult: its size, MIME type and the URL it was read from.
type Download struct {
	Bytes     int64  `json:"bytes"`
	MIME      string `json:"mime"`
	ResultURL string `json:"result_url"`
}

func (r Runtime) DownloadResult(ctx context.Context, value any, writer io.Writer) (Download, error) {
	if writer == nil {
		return Download{}, errors.New("artifact destination writer is required")
	}
	request, err := ResultRequest(value)
	if err != nil {
		return Download{}, err
	}
	request.Into = writer
	response, err := r.Client.Do(ctx, request)
	if err != nil {
		return Download{}, err
	}
	return Download{Bytes: response.Size, MIME: response.Header.Get("Content-Type"), ResultURL: "/api/" + request.Path}, nil
}
