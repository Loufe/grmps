//go:build unix

package contract_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/clibinary"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
	"github.com/Loufe/grmps/internal/write/native"
)

func startQueuedServer(t *testing.T) *contractServer {
	t.Helper()
	return startContainer(t, 5, true)
}

// startWorker runs a Celery worker in the server's container, sharing its
// filesystem broker and result database. Workers start only when a contract
// explicitly allows its pending jobs to run.
func (server *contractServer) startWorker(t *testing.T) {
	t.Helper()
	log, err := os.Create(filepath.Join(t.TempDir(), "worker.log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("docker", "exec", server.container, "sh", "-c", `echo $$ > `+queueDir+`/worker.pid && exec python3 -m celery -A gramps_webapi.celery:celery worker --pool=solo --concurrency=1 --without-gossip --without-mingle --without-heartbeat --loglevel=INFO`)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		testcheck.Check(t).Error(log.Close())
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
		defer cancel()
		if output, err := exec.CommandContext(ctx, "docker", "exec", server.container, "sh", "-c", `kill -TERM "$(cat `+queueDir+`/worker.pid)"`).CombinedOutput(); err != nil {
			t.Errorf("stop disposable worker: %v\n%s", err, output)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("disposable worker exited unexpectedly: %v", err)
			}
		case <-ctx.Done():
			if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				t.Error(err)
			}
			// The killed docker exec reports its signal exit; anything else is a failure.
			var exit *exec.ExitError
			if err := <-done; err != nil && !errors.As(err, &exit) {
				t.Errorf("wait for killed disposable worker: %v", err)
			}
		}
		testcheck.Check(t).Error(log.Close())
		if t.Failed() {
			data, err := os.ReadFile(log.Name())
			if err != nil {
				t.Errorf("read disposable worker log: %v", err)
				return
			}
			t.Logf("disposable worker log: %s", data)
		}
	})
}

// Every recovery invocation starts a new CLI process using only saved state.
func queuedRun(t *testing.T, binary string, server *contractServer, args ...string) (resource.Object, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, append(slices.Clone(server.base), args...)...)
	cmd.Env = server.processEnv()
	var output, diagnostics bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &diagnostics
	err := cmd.Run()
	var value resource.Object
	if output.Len() > 0 {
		if decodeErr := jsoninput.DecodeStrict(output.Bytes(), &value); decodeErr != nil {
			t.Fatalf("CLI returned invalid JSON: %v\n%s\n%s", decodeErr, output.String(), diagnostics.String())
		}
	}
	if err != nil {
		return value, fmt.Errorf("CLI failed: %w; %s", err, diagnostics.String())
	}
	return value, nil
}

func countQueuedDispatches(t *testing.T, server *contractServer) *atomic.Int32 {
	t.Helper()
	target, err := url.Parse(server.base[1])
	if err != nil {
		t.Fatal(err)
	}
	reverse := httputil.NewSingleHostReverseProxy(target)
	var dispatches atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && (r.URL.Path == "/api/transactions/" || r.URL.Path == "/api/media/archive/upload/zip" || strings.HasSuffix(r.URL.Path, "/undo") || strings.HasSuffix(r.URL.Path, "/repair")) {
			dispatches.Add(1)
		}
		reverse.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	server.base = slices.Clone(server.base)
	server.base[1] = proxy.URL
	cfg, err := config.Load(t.Context(), server.base[3])
	if err != nil {
		t.Fatal(err)
	}
	cfg.URL = proxy.URL + "/api/"
	if err := config.Save(server.base[3], cfg); err != nil {
		t.Fatal(err)
	}
	server.control(t, proxy.URL, 5*time.Second, *server.tokens)
	return &dispatches
}

func interruptQueuedCLI(t *testing.T, binary string, server *contractServer, receiptPath string, args []string, signal syscall.Signal) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, append(slices.Clone(server.base), args...)...)
	cmd.Env = server.processEnv()
	var output, diagnostics bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &diagnostics
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	jobID := ""
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for jobID == "" {
		select {
		case <-ctx.Done():
			waitErr := <-done
			t.Fatalf("CLI never persisted pending native job: %v\n%s\n%s", waitErr, output.String(), diagnostics.String())
		case err := <-done:
			t.Fatalf("CLI exited before interruption: %v\n%s\n%s", err, output.String(), diagnostics.String())
		case <-tick.C:
			if receiptPath != "" {
				receipt, err := native.ReadImportReceipt(t.Context(), receiptPath)
				if err == nil && receipt.JobStatus.Str("state") == "PENDING" {
					jobID = receipt.JobID
				}
			} else {
				fence, err := native.ReadFence(t.Context(), server.sharedWriteLockPath())
				if err == nil {
					jobID = fence.JobID
				}
			}
		}
	}
	if err := cmd.Process.Signal(signal); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || signal == syscall.SIGINT && !strings.Contains(diagnostics.String(), "canceled") {
		t.Fatalf("CLI interruption did not preserve cancellation: %v\n%s\n%s", err, output.String(), diagnostics.String())
	}
	if signal == syscall.SIGKILL {
		status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
		if !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
			t.Fatal("CLI did not exit through forced termination", cmd.ProcessState)
		}
	}
	fence, err := native.ReadFence(t.Context(), server.sharedWriteLockPath())
	if err != nil || fence.JobID != jobID {
		t.Fatal("CLI process exit lost pending fence", fence, err)
	}
	return jobID
}

type queuedOperation struct {
	args    []string
	receipt string
	verify  func()
}

func prepareQueuedOperation(t *testing.T, server *contractServer, operation string) queuedOperation {
	t.Helper()
	path := filepath.Join(t.TempDir(), "receipt.json")
	switch operation {
	case "import":
		dir := t.TempDir()
		file := filepath.Join(dir, "old.txt")
		if err := os.WriteFile(file, []byte("Old bytes"), 0600); err != nil {
			t.Fatal(err)
		}
		media := server.written(t, "", "media", "upload", file)
		handle := media.Str("handle")
		content := []byte("Restored queued bytes")
		before := server.stored(t, resource.Media, handle)
		after, err := resource.Clone(before)
		if err != nil {
			t.Fatal(err)
		}
		after["path"], after["checksum"] = "missing.txt", fmt.Sprintf("%x", md5.Sum(content))
		if _, err := testWriteRuntime(t, server.writer).Execute(t.Context(), []write.Step{{Type: resource.Media, Before: before, After: after}}); err != nil {
			t.Fatal(err)
		}
		var archive bytes.Buffer
		writer := zip.NewWriter(&archive)
		member, err := writer.Create("missing.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write(content); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		zipPath := filepath.Join(dir, "archive.zip")
		if err := os.WriteFile(zipPath, archive.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		tree := server.command(t, "", "tree", "get", "-").Str("id")
		preview := server.command(t, "", "media", "import-archive", zipPath, "--target-tree", tree, "--dry-run")
		return queuedOperation{args: []string{"media", "import-archive", zipPath, "--target-tree", tree, "--expect", preview.Str("review_hash"), "--receipt", path, "--poll-interval", "100ms"}, receipt: path, verify: func() {
			response, err := server.client.Get(t.Context(), "media/"+handle+"/file", nil)
			if err != nil || !bytes.Equal(response.Body, content) {
				t.Fatal("queued archive restored incorrect bytes", err)
			}
		}}
	case "maintenance":
		preview := server.command(t, "", "tree", "repair", "--dry-run")
		return queuedOperation{args: []string{"tree", "repair", "--expect", preview.Str("review_hash"), "--poll-interval", "100ms"}, verify: func() {
			server.command(t, "", "tree", "get", "-")
		}}
	default:
		t.Fatal("unsupported queued operation", operation)
		return queuedOperation{}
	}
}

func TestQueuedNativeProcessInterruptionAndRecovery(t *testing.T) {
	requireContract(t, "GRMPS_CONTRACT_QUEUED")
	binary := clibinary.Path(t)
	for _, operation := range []string{"import", "maintenance"} {
		t.Run(operation, func(t *testing.T) {
			server := startQueuedServer(t)
			dispatches := countQueuedDispatches(t, server)
			prepared := prepareQueuedOperation(t, server, operation)
			signal := syscall.SIGINT
			if operation == "import" {
				signal = syscall.SIGKILL
			}
			jobID := interruptQueuedCLI(t, binary, server, prepared.receipt, prepared.args, signal)
			status := server.command(t, "", "server-job", "get", jobID)
			if status.Str("state") != "PENDING" || dispatches.Load() != 1 {
				t.Fatal("workerless job escaped pending state", status, dispatches.Load())
			}
			boundary, err := resource.TransactionBoundary(t.Context(), server.client)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := queuedRun(t, binary, server, "notes", "create", "--text", "Blocked while pending", "--lock-timeout", "0s"); err == nil {
				t.Fatal("process exit permitted a new writer while native job remained pending")
			}
			if current, err := resource.TransactionBoundary(t.Context(), server.client); err != nil || current != boundary {
				t.Fatal("pending fence allowed an unrelated native write", current, boundary, err)
			}
			if _, err := queuedRun(t, binary, server, prepared.args...); err == nil || dispatches.Load() != 1 {
				t.Fatal("pending fence permitted redispatch", err, dispatches.Load())
			}
			pending := server.command(t, "", "tree", "pending", "status")
			if pending["can_release"] != false {
				t.Fatal("pending native job permitted fence release", pending)
			}
			server.startWorker(t)
			if operation == "maintenance" {
				if _, err := queuedRun(t, binary, server, "server-job", "wait", jobID, "--poll-interval", "100ms", "--max-wait", "20s"); err != nil {
					t.Fatal(err)
				}
				pending, err := queuedRun(t, binary, server, "tree", "pending", "status")
				if err != nil || pending["can_release"] != true || pending.Obj("job").Str("state") != "SUCCESS" {
					t.Fatal("maintenance completion was not confirmed", pending, err)
				}
				if _, err := queuedRun(t, binary, server, "tree", "pending", "release", "--expect", pending.Str("recovery_hash")); err != nil {
					t.Fatal(err)
				}
			} else {
				verified, err := queuedRun(t, binary, server, "receipt", "verify", prepared.receipt, "--poll-interval", "100ms", "--max-wait", "20s")
				if err != nil || verified["verified"] != true {
					t.Fatal("process recovery did not verify data", verified, err)
				}
			}
			prepared.verify()
			if dispatches.Load() != 1 {
				t.Fatal("fresh CLI recovery repeated dispatch", dispatches.Load())
			}
			if _, err := os.Stat(lock.FencePath(server.sharedWriteLockPath())); !os.IsNotExist(err) {
				t.Fatal("completed recovery retained fence", err)
			}
		})
	}
}

// Undo always runs as a server job: the CLI reports a job it did not follow
// to the end and leaves it to server-job; the job itself refuses a record
// changed since the transaction.
func TestQueuedUndoJobContract(t *testing.T) {
	requireContract(t, "GRMPS_CONTRACT_QUEUED")
	binary := clibinary.Path(t)
	server := startQueuedServer(t)
	dispatches := countQueuedDispatches(t, server)
	undo := func(text string) (string, []string) {
		handle := server.written(t, "", "notes", "create", "--text", "Original").Str("handle")
		server.command(t, "", "notes", "edit", handle, "--text", text)
		history := server.command(t, "", "history", "list", "--page-size", "1")
		return handle, []string{"history", "undo", resource.List(history["records"])[0].Str("id"), "--poll-interval", "100ms"}
	}
	text := func(handle string) string { return server.stored(t, resource.Notes, handle).Obj("text").Str("string") }
	conflicting, args := undo("Changed")
	started := server.command(t, "", append(args, "--wait=false")...)
	if started.Str("outcome") != "started" || started["verified"] != false || started.Obj("result").Str("job_id") == "" {
		t.Fatal("queued undo was not reported as started", started)
	}
	server.command(t, "", "notes", "edit", conflicting, "--text", "Foreign edit")
	restored, args := undo("Changed")
	_, err := queuedRun(t, binary, server, append(args, "--max-wait", "1s")...)
	unfinished := regexp.MustCompile(`server-job get ([^:\s]+)`).FindStringSubmatch(fmt.Sprint(err))
	if unfinished == nil {
		t.Fatal("unfinished undo job did not point to server-job", err)
	}
	if text(restored) != "Changed" || dispatches.Load() != 2 {
		t.Fatal("workerless queue executed an undo", text(restored), dispatches.Load())
	}
	server.startWorker(t)
	if _, err := queuedRun(t, binary, server, "server-job", "wait", started.Obj("result").Str("job_id"), "--poll-interval", "100ms", "--max-wait", "20s"); err == nil || text(conflicting) != "Foreign edit" {
		t.Fatal("undo job overwrote a later edit", err, text(conflicting))
	}
	if _, err := queuedRun(t, binary, server, "server-job", "wait", unfinished[1], "--poll-interval", "100ms", "--max-wait", "20s"); err != nil || text(restored) != "Original" {
		t.Fatal("unfinished undo job did not restore the note", err, text(restored))
	}
	if dispatches.Load() != 2 {
		t.Fatal("undo was dispatched again", dispatches.Load())
	}
}

// processEnv is the same isolated environment for a CLI binary run.
func (s session) processEnv() []string {
	env := []string{"GRAMPS_CONFIG_DIR=" + s.configDir}
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "GRAMPS_") {
			env = append(env, item)
		}
	}
	return env
}
