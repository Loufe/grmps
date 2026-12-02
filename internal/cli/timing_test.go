package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestCommandDeadlineSpansMultipleRequests(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1"}`)
	server.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2"}`)
	const budget = time.Minute
	start := time.Now()
	_, diagnostic, err := execute(t, "", append(base, "people", "list", "--all", "--page-size", "1",
		"--timeout", "10m", "--deadline", budget.String(), "--verbose", "--error-format", "json")...)
	end := time.Now()
	if err != nil {
		t.Fatalf("paged read failed: %v\n%s", err, diagnostic)
	}
	var deadlines []time.Time
	for line := range strings.Lines(diagnostic) {
		var request requestDiagnostic
		if err := jsoninput.Decode([]byte(line), &request); err != nil {
			t.Fatal(err)
		}
		if request.Diagnostic != "request" || request.Path != "/api/people/" {
			continue
		}
		deadline, err := time.Parse(time.RFC3339Nano, request.DeadlineAt)
		if err != nil {
			t.Fatal(err)
		}
		deadlines = append(deadlines, deadline)
	}
	if len(deadlines) != 2 || !deadlines[0].Equal(deadlines[1]) || deadlines[0].Before(start.Add(budget)) || deadlines[0].After(end.Add(budget)) {
		t.Fatalf("expected both requests to share the command deadline: %v\n%s", deadlines, diagnostic)
	}
}

func TestWriteLockTimeoutAndCommandDeadline(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	entered, allow, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var firstRequest atomic.Bool
	server.Override("POST /api/notes/{$}", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if firstRequest.CompareAndSwap(false, true) {
			close(entered)
			select {
			case <-allow:
			case <-r.Context().Done():
				return
			}
		}
		next(w, r)
	})
	var firstErr error
	go func() {
		defer close(done)
		_, _, firstErr = execute(t, "", append(base, "notes", "create", "--text", "First writer", "--timeout", "1m")...)
	}()
	release := sync.OnceFunc(func() { close(allow) })
	defer func() {
		release()
		<-done
	}()
	select {
	case <-entered:
	case <-done:
		t.Fatal("first writer finished before reaching the server", firstErr)
	case <-time.After(30 * time.Second):
		t.Fatal("first writer never reached the server")
	}
	for _, args := range [][]string{
		{"--lock-timeout", "0"},
		{"--lock-timeout", "20ms"},
		{"--lock-timeout", "1s", "--deadline", "20ms"},
	} {
		out, diagnostic, err := execute(t, "", append(append(base, "notes", "create", "--text", "Research"), args...)...)
		if err == nil || out != "" || len(mutations(server.Requests())) != 1 {
			t.Fatalf("blocked writer escaped its timeout: %v: %s, %s, %v", args, out, diagnostic, err)
		}
		if args[1] == "0" && strings.Contains(diagnostic, "Waiting for") {
			t.Fatal("nonwaiting command announced a wait", diagnostic)
		}
		if args[1] != "0" && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("lock lost timeout cause", err)
		}
	}
	release()
	<-done
	if firstErr != nil || len(server.Records(resource.Notes)) != 1 {
		t.Fatal("first writer did not finish successfully", firstErr, server.Records(resource.Notes))
	}
}

func TestDeadlinePreservesCommittedStepsAndUncertainWrite(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","note_list":[]}`)
	var committed atomic.Bool
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.Method == "PUT" {
			next(httptest.NewRecorder(), r)
			committed.Store(true)
			<-r.Context().Done()
			return
		}
		if committed.Load() {
			// Resolving the interrupted write cannot read the record either.
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		next(w, r)
	})
	out, diagnostic, err := execute(t, "", append(base, "notes", "create", "--text", "Research", "--to", "person:I1", "--deadline", "1s", "--error-format", "json")...)
	var receipt, failure resource.Object
	if !errors.Is(err, context.DeadlineExceeded) || jsoninput.Decode([]byte(out), &receipt) != nil || jsoninput.Decode([]byte(diagnostic), &failure) != nil || receipt.Str("outcome") != "uncertain" || failure.Obj("error").Str("code") != "timeout" {
		t.Fatalf("deadline obscured a partial write: %s, %s, %v", out, diagnostic, err)
	}
	affected := resource.List(receipt["affected"])
	if len(affected) != 2 || affected[0]["verified"] != true || affected[1]["verified"] != false || len(fake.Records(resource.Notes)) != 1 || len(mutations(fake.Requests())) != 2 || !strings.Contains(out, "recovery") {
		t.Fatalf("deadline lost recovery identities or repeated a write: %s", out)
	}
}

func TestTimingOptionsRejectNegativesBeforeRequestsAndRespectCaller(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	for _, flag := range []string{"--deadline", "--lock-timeout"} {
		if _, _, err := execute(t, "", append(base, "status", flag, "-1s")...); err == nil || len(server.Requests()) != 0 {
			t.Fatalf("invalid %s made requests: %v", flag, err)
		}
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	var out, diagnostic bytes.Buffer
	err := Run(ctx, "test", append(base, "status", "--deadline", "1h"), Streams{Out: &out, Err: &diagnostic}, environment(t))
	if !errors.Is(err, context.DeadlineExceeded) || len(server.Requests()) != 0 {
		t.Fatalf("command extended its caller's deadline: %s, %v", diagnostic.String(), err)
	}
	if _, _, err := execute(t, "", append(base, "people", "list", "--result", "record", "--deadline", "0", "--lock-timeout", "0")...); err != nil {
		t.Fatal("zero deadline prevented a normal read", err)
	}
}

func TestRequestTimeoutMustBePositiveBeforeAnyRequest(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	setCGNDB(t, base[1])
	for _, command := range [][]string{
		{"status"},
		{"maps", "gazetteer", "search", "Example"},
		{"maps", "gazetteer", "get", "ABCDE"},
	} {
		for _, timeout := range []string{"0", "-1s"} {
			t.Run(strings.Join(command, " ")+"/"+timeout, func(t *testing.T) {
				args := append(append([]string{}, base...), command...)
				out, diagnostic, err := execute(t, "", append(args, "--timeout", timeout, "--error-format", "json")...)
				var report resource.Object
				if ExitCode(err) != ExitUsage || out != "" || jsoninput.Decode([]byte(diagnostic), &report) != nil || report.Obj("error").Str("code") != "invalid_input" || !strings.Contains(diagnostic, `for \"--timeout\" flag: must be positive`) {
					t.Fatalf("invalid timeout was not a usage error: %s, %s, %v", out, diagnostic, err)
				}
				if len(server.Requests()) != 0 {
					t.Fatal("invalid timeout dispatched a request")
				}
			})
		}
	}
}
