package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestCommandDeadlineInterruptsInputBeforeAnyRequest(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	server := grampsfake.New(t)
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"request body", []string{"api", "POST", "notes/", "--data", "@-", "--no-auth"}},
		{"note text", []string{"notes", "create", "--text", "@-"}},
		{"password stdin", []string{"auth", "login", "--username", "tester", "--password", "@-"}},
		{"username prompt", []string{"auth", "login"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input, writer := io.Pipe()
			defer func() { testcheck.Check(t).Error(input.Close()) }()
			defer func() { testcheck.Check(t).Error(writer.Close()) }()
			reader := &startedInput{ReadCloser: input, started: make(chan struct{})}
			configPath := filepath.Join(t.TempDir(), "session.json")
			args := append([]string{"--url", server.URL, "--config", configPath, "--deadline", "250ms", "--error-format", "json"}, tc.args...)
			var output, diagnostics bytes.Buffer
			done := make(chan error, 1)
			go func() {
				done <- Run(context.Background(), "test", args, Streams{In: reader, Out: &output, Err: &diagnostics}, environment(t))
			}()
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) || ExitCode(err) != 1 {
					t.Fatalf("deadline lost while reading input: %v", err)
				}
			case <-time.After(2 * time.Second):
				_ = writer.Close()
				if err := <-done; err != nil {
					t.Logf("command stopped during cleanup: %v", err)
				}
				t.Fatal("command waited for input after its deadline")
			}
			select {
			case <-reader.started:
			default:
				t.Fatal("deadline expired before the fixture started reading stdin")
			}
			if output.Len() != 0 || len(server.Requests()) != 0 {
				t.Fatalf("cancelled input escaped to execution: output=%s, requests=%d", &output, len(server.Requests()))
			}
			if _, err := os.Stat(configPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("cancelled login created a session: %v", err)
			}
			decoder := json.NewDecoder(&diagnostics)
			var final resource.Object
			for {
				var value resource.Object
				if err := decoder.Decode(&value); errors.Is(err, io.EOF) {
					break
				} else if err != nil {
					t.Fatalf("invalid structured diagnostic: %v", err)
				}
				if value["error"] != nil {
					final = value
				}
			}
			if final.Obj("error").Str("code") != "timeout" {
				t.Fatalf("missing structured timeout: %v", final)
			}
			lateWrite := make(chan error, 1)
			go func() {
				_, err := writer.Write([]byte("late input"))
				lateWrite <- err
			}()
			select {
			case err := <-lateWrite:
				if !errors.Is(err, io.ErrClosedPipe) {
					t.Fatalf("cancelled pipe read was left running: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("cancelled stdin remained open")
			}
		})
	}
}

func TestCommandInputRespectsCallerCancellation(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	for _, args := range [][]string{
		{"api", "POST", "notes/", "--data", "@-", "--no-auth"},
		{"--url", "http://127.0.0.1:1", "--config", filepath.Join(t.TempDir(), "session.json"), "auth", "login", "--username", "tester", "--password", "@-"},
	} {
		input, writer := io.Pipe()
		reader := &startedInput{ReadCloser: input, started: make(chan struct{})}
		var output, diagnostics bytes.Buffer
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- Run(ctx, "test", args, Streams{In: reader, Out: &output, Err: &diagnostics}, environment(t))
		}()
		select {
		case <-reader.started:
		case <-time.After(time.Second):
			cancel()
			_ = writer.Close()
			if err := <-done; err != nil {
				t.Logf("command stopped during cleanup: %v", err)
			}
			t.Fatal("command did not start reading stdin")
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) || !strings.Contains(diagnostics.String(), "context canceled") || output.Len() != 0 {
				t.Fatalf("caller cancellation was ignored: %s, %s, %v", &output, &diagnostics, err)
			}
		case <-time.After(time.Second):
			_ = writer.Close()
			if err := <-done; err != nil {
				t.Logf("command stopped during cleanup: %v", err)
			}
			t.Fatal("command stayed blocked after caller cancellation")
		}
		_ = writer.Close()
		_ = input.Close()
	}
}

type startedInput struct {
	io.ReadCloser
	started chan struct{}
	once    sync.Once
}

func (input *startedInput) Read(data []byte) (int, error) {
	input.once.Do(func() { close(input.started) })
	return input.ReadCloser.Read(data)
}

func TestReadInputPreservesBytesAndSuccessfulInputOwnership(t *testing.T) {
	t.Parallel()
	payload := "  text with @ and a trailing newline\n"
	path := filepath.Join(t.TempDir(), "input.txt")
	if err := os.WriteFile(path, []byte(payload), 0600); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{payload, "@" + path, "@-"} {
		input := &closeTrackedInput{Reader: strings.NewReader(payload)}
		ctx, cancel := context.WithCancel(context.WithValue(context.Background(), runScope{}, Scope{}))
		cmd := &cobra.Command{}
		cmd.SetContext(ctx)
		cmd.SetIn(input)
		data, err := readInput(cmd, value)
		cancel()
		if err != nil || string(data) != payload || input.closed.Load() {
			t.Fatalf("input changed or successful input closed: %q, closed=%v, %v", data, input.closed.Load(), err)
		}
	}
}

func TestObjectFlagNamesItsFlag(t *testing.T) {
	t.Parallel()
	var value string
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	cmd.Flags().StringVar(&value, "match", "", "")
	if object, err := objectFlag(cmd, "match", value); object != nil || err != nil {
		t.Fatalf("unsupplied flag decoded: %v, %v", object, err)
	}
	for _, invalid := range []string{"[]", "null", `{"a":1} {}`} {
		if err := cmd.Flags().Set("match", invalid); err != nil {
			t.Fatal(err)
		}
		if object, err := objectFlag(cmd, "match", invalid); object != nil || err == nil || err.Error() != "--match needs one JSON object" || ExitCode(err) != ExitUsage {
			t.Fatalf("%s: wrong rejection: %v, %v", invalid, object, err)
		}
	}
	object, err := objectFlag(cmd, "match", `{"ref":"child"}`)
	if err != nil || object.Str("ref") != "child" {
		t.Fatalf("object not decoded: %v, %v", object, err)
	}
}

type closeTrackedInput struct {
	io.Reader
	closed atomic.Bool
}

func (input *closeTrackedInput) Close() error {
	input.closed.Store(true)
	return nil
}

func TestCancelledContextDoesNotConsumeInput(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	input := &closeTrackedInput{Reader: strings.NewReader("must remain unread")}
	data, err := readContextInput(ctx, input, io.ReadAll)
	remaining, readErr := io.ReadAll(input)
	if !errors.Is(err, context.Canceled) || len(data) != 0 || readErr != nil || string(remaining) != "must remain unread" || input.closed.Load() {
		t.Fatalf("cancelled command consumed input: %q, remaining=%q, closed=%v, %v", data, remaining, input.closed.Load(), err)
	}
}

func TestCancellationReturnsForCustomInputWithoutClose(t *testing.T) {
	t.Parallel()
	input := &blockedInput{started: make(chan struct{}), release: make(chan struct{}), finished: make(chan struct{})}
	releaseInput := sync.OnceFunc(func() { close(input.release) })
	defer releaseInput()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := readContextInput(ctx, input, io.ReadAll)
		done <- err
	}()
	testcheck.Receive(t, input.started, "custom input to start a read")
	cancel()
	if err := testcheck.Receive(t, done, "custom input command to return after cancellation"); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost custom-reader cancellation: %v", err)
	}
	releaseInput()
	testcheck.Receive(t, input.finished, "custom input read to finish")
}

type blockedInput struct{ started, release, finished chan struct{} }

func (input *blockedInput) Read([]byte) (int, error) {
	close(input.started)
	<-input.release
	close(input.finished)
	return 0, io.EOF
}
