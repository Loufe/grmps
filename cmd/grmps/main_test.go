//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/cli"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestSignalCancellation(t *testing.T) {
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		for _, writing := range []bool{false, true} {
			name := "read"
			if writing {
				name = "committed write"
			}
			t.Run(sig.String()+"/"+name, func(t *testing.T) {
				fake := grampsfake.New(t)
				started := make(chan struct{}, 1)
				fake.Override("/", holdCommandRequest(t, writing, started))
				args := []string{"--url", fake.URL, "--config", filepath.Join(t.TempDir(), "session.json"), "--error-format", "json"}
				if writing {
					args = append(args, "notes", "create", "--text", "Signal test")
				} else {
					args = append(args, "status")
				}
				encoded, err := json.Marshal(args)
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSignalProcess$")
				for _, item := range os.Environ() {
					if !strings.HasPrefix(item, "GRAMPS") {
						child.Env = append(child.Env, item)
					}
				}
				child.Env = append(child.Env, "GRAMPS_CONFIG_DIR="+t.TempDir(), "GRAMPS_TOKEN="+grampsfake.Token, "GRMPS_SIGNAL_HELPER="+string(encoded))
				var out, diagnostic bytes.Buffer
				child.Stdout, child.Stderr = &out, &diagnostic
				if err := child.Start(); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- child.Wait() }()
				select {
				case <-started:
				case err := <-done:
					t.Fatalf("child stopped before request: %v; %s", err, diagnostic.String())
				case <-ctx.Done():
					err := <-done
					t.Fatalf("child did not start request: %v", err)
				}
				if err := child.Process.Signal(sig); err != nil {
					cancel()
					waitErr := <-done
					t.Fatalf("signal child: %v; wait: %v", err, waitErr)
				}
				err = <-done
				var exit *exec.ExitError
				wantExit := cli.ExitInterrupted
				if writing {
					wantExit = cli.ExitUncertain
				}
				if !errors.As(err, &exit) || exit.ExitCode() != wantExit {
					t.Fatalf("signal bypassed CLI error handling: %v; %s", err, diagnostic.String())
				}
				var failure resource.Object
				if err := jsoninput.Decode(diagnostic.Bytes(), &failure); err != nil || failure.Obj("error").Str("code") != "canceled" || !strings.Contains(failure.Obj("error").Str("message"), "interrupted by signal") {
					t.Fatalf("signal lost structured cancellation: %s; %v", diagnostic.String(), err)
				}
				if !writing {
					if out.Len() != 0 {
						t.Fatalf("canceled read returned partial output: %s", out.String())
					}
					return
				}
				var receipt resource.Object
				if err := jsoninput.Decode(out.Bytes(), &receipt); err != nil || receipt.Str("outcome") != "uncertain" {
					t.Fatalf("signal lost write outcome: %s; %v", out.String(), err)
				}
				notes := fake.Records(resource.Notes)
				affected := resource.List(receipt["affected"])
				if len(notes) != 1 || len(affected) != 1 || affected[0].Str("handle") != notes[0].Str("handle") || !strings.Contains(out.String(), "recovery") {
					t.Fatalf("signal lost committed creation's recovery handle: %s; notes=%v", out.String(), notes)
				}
			})
		}
	}
}

// holdCommandRequest reports the command's request on started and holds it
// until the signal cancels it. A write's creation is committed first, but its
// response is lost.
func holdCommandRequest(t *testing.T, writing bool, started chan<- struct{}) func(http.ResponseWriter, *http.Request, http.HandlerFunc) {
	return func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		// The token session reads the server version before the command's request.
		if r.URL.Path == "/api/metadata/server/" {
			next(w, r)
			return
		}
		if writing {
			if r.Method != "POST" || r.URL.Path != "/api/notes/" {
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			next(httptest.NewRecorder(), r)
		}
		started <- struct{}{}
		<-r.Context().Done()
	}
}

// Run the actual entry point in a child so os.Exit and OS signals are tested.
func TestSignalProcess(t *testing.T) {
	encoded := os.Getenv("GRMPS_SIGNAL_HELPER")
	if encoded == "" {
		return
	}
	var args []string
	if err := json.Unmarshal([]byte(encoded), &args); err != nil {
		t.Fatal(err)
	}
	os.Args = append([]string{os.Args[0]}, args...)
	main()
	os.Exit(0)
}

func TestSecondSignalForcesExit(t *testing.T) {
	exited := make(chan int, 1)
	var diagnostic bytes.Buffer
	ctx, stop := interruptContext(context.Background(), &diagnostic, func(code int) { exited <- code })
	defer stop()
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("first signal did not cancel the command")
	}
	if cause := context.Cause(ctx); !errors.Is(cause, cli.ErrInterrupted) {
		t.Fatalf("cancellation cause = %v", cause)
	}
	select {
	case code := <-exited:
		t.Fatalf("first signal exited %d before the command stopped", code)
	default:
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-exited:
		if code != cli.ExitInterrupted || !strings.Contains(diagnostic.String(), "second signal") {
			t.Fatalf("second signal exited %d: %s", code, diagnostic.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("second signal did not force exit")
	}
}

// runClosedStdout runs the entry point in a child whose stdout reader is closed.
func runClosedStdout(t *testing.T, args []string) (int, string) {
	t.Helper()
	encoded, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	testcheck.Check(t).Error(reader.Close())
	defer func() { testcheck.Check(t).Error(writer.Close()) }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSignalProcess$")
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "GRAMPS") {
			child.Env = append(child.Env, item)
		}
	}
	child.Env = append(child.Env, "GRAMPS_CONFIG_DIR="+t.TempDir(), "GRAMPS_TOKEN="+grampsfake.Token, "GRMPS_SIGNAL_HELPER="+string(encoded))
	var diagnostic bytes.Buffer
	child.Stdout, child.Stderr = writer, &diagnostic
	err = child.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return child.ProcessState.ExitCode(), diagnostic.String()
}

func TestBrokenPipeWithoutWriteOutcomeExitsQuietly(t *testing.T) {
	fake := grampsfake.New(t)
	code, diagnostic := runClosedStdout(t, []string{"--url", fake.URL, "--config", filepath.Join(t.TempDir(), "session.json"), "notes", "list"})
	if code != 0 || diagnostic != "" {
		t.Fatalf("closed stdout reader exited %d with diagnostic %q", code, diagnostic)
	}
}

func TestBrokenPipeDuringHelpExitsQuietly(t *testing.T) {
	code, diagnostic := runClosedStdout(t, []string{"notes", "list", "--help"})
	if code != 0 || diagnostic != "" {
		t.Fatalf("closed stdout reader exited %d with diagnostic %q", code, diagnostic)
	}
}

func TestBrokenPipeKeepsCompletedWriteOutcome(t *testing.T) {
	fake := grampsfake.New(t)
	args := []string{"--url", fake.URL, "--config", filepath.Join(t.TempDir(), "session.json"), "--error-format", "json", "notes", "create", "--text", "Broken pipe test"}
	code, diagnostic := runClosedStdout(t, args)
	if code != 1 {
		t.Fatalf("broken pipe bypassed CLI error handling: exit %d; %s", code, diagnostic)
	}
	var failure resource.Object
	if err := jsoninput.Decode([]byte(diagnostic), &failure); err != nil || failure.Obj("error").Str("code") != "output" || failure.Str("outcome") != "created" || failure["verified"] != true || failure["execution_completed"] != true {
		t.Fatalf("broken pipe lost completed write outcome: %s; %v", diagnostic, err)
	}
	notes := fake.Records(resource.Notes)
	affected := resource.List(failure["affected"])
	if len(notes) != 1 || len(affected) != 1 || affected[0].Str("handle") != notes[0].Str("handle") || !strings.Contains(diagnostic, "recovery") {
		t.Fatalf("broken pipe lost recovery handle: %s; notes=%v", diagnostic, notes)
	}
}
