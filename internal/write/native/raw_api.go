package native

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
)

// RawResult is a sent raw API mutation: the server's response and the outcome
// it reports.
type RawResult struct {
	write.Result
	Response *gramps.Response
	// Reported is set when the response listed the changes the server committed.
	Reported bool
}

// RawAPI sends one mutation under the ordinary write lock. It refuses the
// routes endpoint.RefuseRawOperation reserves for typed commands. A mutation streaming
// its response into request.Into reports an unverified update.
func RawAPI(ctx context.Context, s *write.Session, request gramps.Request) (RawResult, error) {
	if err := s.Active(); err != nil {
		return RawResult{}, write.Rejected(err)
	}
	u, err := s.Client().URL(request.Path, request.Query)
	if err != nil {
		return RawResult{}, write.Rejected(err)
	}
	if err := endpoint.RefuseRawOperation(request.Method, u); err != nil {
		return RawResult{}, write.Rejected(err)
	}
	if err := CheckReplacement(ctx, s.Client(), request); err != nil {
		return RawResult{}, write.Rejected(err)
	}
	response, err := s.Send(ctx, write.Exempt(write.RawAPI), request)
	if err != nil {
		return RawResult{}, rawRequestFailure(request, err)
	}
	return rawResult(response, request.Into == nil), nil
}

// rawResult describes a sent mutation: the changes a readable response lists,
// or otherwise an unverified update.
func rawResult(response *gramps.Response, readable bool) RawResult {
	result := RawResult{Response: response, Result: write.Result{Outcome: planmodel.Outcome{Outcome: planmodel.Updated, Affected: []planmodel.Record{}}}}
	var changes []resource.Object
	if readable && jsoninput.Decode(response.Body, &changes) == nil && changes != nil {
		if outcome, ok := reportedChanges(changes); ok {
			result.Outcome, result.Diff, result.Reported = outcome, transactionDiffs(changes), true
		}
	}
	return result
}

// reportedChanges describes server-reported changes without claiming a
// verified readback. Generic API mutations use this weaker guarantee.
func reportedChanges(changes []resource.Object) (planmodel.Outcome, bool) {
	result := planmodel.Outcome{Outcome: planmodel.Unchanged, Affected: []planmodel.Record{}, Verified: false}
	for _, change := range changes {
		status := map[string]planmodel.Status{"add": planmodel.Created, "update": planmodel.Updated, "delete": planmodel.Deleted}[change.Str("type")]
		if status == "" {
			return planmodel.Outcome{}, false
		}
		record := change.Obj("new")
		if record == nil {
			record = change.Obj("old")
		}
		handle := change.Str("handle")
		if handle == "" {
			handle = record.Str("handle")
		}
		class := strings.ToLower(change.Str("_class"))
		if class == "" {
			class = strings.ToLower(record.Str("_class"))
		}
		kind, ok := resource.Find(class)
		if !ok || handle == "" {
			return planmodel.Outcome{}, false
		}
		result.Affected = append(result.Affected, planmodel.Record{Type: kind.Singular, Handle: handle, GrampsID: record.Str("gramps_id"), Outcome: status})
		if result.Outcome == planmodel.Unchanged || status == planmodel.Created {
			result.Outcome = status
		} else if result.Outcome != planmodel.Created && result.Outcome != status {
			result.Outcome = planmodel.Updated
		}
	}
	return result, true
}

// transactionDiffs describes each reported change as a record diff.
func transactionDiffs(changes []resource.Object) []planmodel.RecordDiff {
	out := []planmodel.RecordDiff{}
	for _, change := range changes {
		before, after := change.Obj("old"), change.Obj("new")
		name := change.Str("_class")
		if name == "" {
			name = after.Str("_class")
		}
		if name == "" {
			name = before.Str("_class")
		}
		kind, ok := resource.Find(name)
		if !ok || before == nil && after == nil {
			return nil
		}
		out = append(out, write.Diff(kind, before, after))
	}
	return out
}

// rawRequestFailure reports a failed synchronous mutation. A request that may
// have committed names the record its path or body identifies.
func rawRequestFailure(request gramps.Request, err error) error {
	if !write.MayHaveCommitted(err) {
		return write.Rejected(err)
	}
	outcome := planmodel.Outcome{Outcome: planmodel.Uncertain, Affected: []planmodel.Record{}}
	if u, parseErr := url.Parse(request.Path); parseErr == nil {
		parts := strings.Split(strings.Trim(strings.TrimPrefix(u.Path, "/api/"), "/"), "/")
		if kind, ok := resource.Find(parts[0]); ok {
			var record resource.Object
			_ = jsoninput.Decode(request.Body, &record)
			receipt := planmodel.Record{Type: kind.Singular, Handle: record.Str("handle"), GrampsID: record.Str("gramps_id"), Outcome: planmodel.Uncertain}
			if len(parts) == 2 {
				receipt.Handle = parts[1]
			}
			outcome.Affected = append(outcome.Affected, receipt)
		}
	}
	outcome.Recovery = []string{"Inspect the affected records and history before repeating " + strings.ToUpper(request.Method) + " " + request.Path}
	return &write.OutcomeError{Result: outcome, Err: err}
}

// CheckReplacement refuses an incomplete raw PUT. Callers hold the write lock
// while checking against the full stored record and sending the replacement.
func CheckReplacement(ctx context.Context, client *gramps.Client, request gramps.Request) error {
	t, record, err := resource.Replacement(request.Method, request.Path, request.Body)
	if err != nil || record == nil {
		return err
	}
	resp, err := client.Do(ctx, gramps.Request{
		Method: "GET", Path: t.Name + "/" + url.PathEscape(record.Str("handle")), NoAuth: request.NoAuth,
	})
	if err != nil {
		return fmt.Errorf("cannot check %s replacement; no PUT was sent: %w", t.Singular, err)
	}
	var stored resource.Object
	if err := jsoninput.Decode(resp.Body, &stored); err != nil || stored == nil || stored.Str("handle") != record.Str("handle") {
		return errors.New("expected the complete stored record; no PUT was sent")
	}
	if field, err := resource.MissingField(t, stored, record); err != nil {
		return err
	} else if field != "" {
		return fmt.Errorf("PUT replaces the whole %s; replacement is missing field %s; start from the get output (clear lists explicitly with []); no PUT was sent", t.Singular, field)
	}
	if t == resource.People {
		return write.CheckUnsetPrimary(ctx, resource.NewLookup(client), record)
	}
	return nil
}
