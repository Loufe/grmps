package lock

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLocksRefuseSymlinkTargets(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "ordinary-file")
	const content = "unrelated bytes that lock ownership must not replace"
	if err := os.WriteFile(target, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "write.lock")
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	for _, operation := range []struct {
		name string
		run  func() error
	}{
		{"write", func() error {
			release, err := Write(t.Context(), path, Owner{}, 0, nil)
			if err == nil {
				release()
			}
			return err
		}},
		{"session", func() error {
			release, err := Session(t.Context(), path, 0, nil)
			if err == nil {
				release()
			}
			return err
		}},
		{"status", func() error {
			_, err := Inspect(path)
			return err
		}},
	} {
		t.Run(operation.name, func(t *testing.T) {
			if err := operation.run(); err == nil {
				t.Fatal("lock followed a symlink")
			}
			if data, err := os.ReadFile(target); err != nil || string(data) != content {
				t.Fatal("lock changed the symlink target", err)
			}
		})
	}
	dangling := filepath.Join(directory, "dangling.lock")
	missing := filepath.Join(directory, "must-not-be-created")
	if err := os.Symlink(missing, dangling); err != nil {
		t.Fatal(err)
	}
	if release, err := Write(t.Context(), dangling, Owner{}, 0, nil); err == nil {
		release()
		t.Fatal("lock followed a dangling symlink")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("lock created a dangling symlink's target", err)
	}
}

func TestLockNoWaitAndCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "write.lock")
	release, err := Write(context.Background(), path, Owner{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	waited := false
	if _, err := Write(context.Background(), path, Owner{}, 0, func() { waited = true }); err == nil || !strings.Contains(err.Error(), "does not wait") || waited {
		t.Fatalf("busy zero-timeout lock waited: %v, notice=%t", err, waited)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := Write(ctx, path, Owner{}, time.Minute, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lock ignored the parent deadline: %v", err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if _, err := Write(ctx, filepath.Join(t.TempDir(), "free.lock"), Owner{}, 0, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled command acquired a free lock: %v", err)
	}
	if _, err := Write(context.Background(), path, Owner{}, -time.Second, nil); err == nil {
		t.Fatal("negative timeout accepted")
	}
}

func TestLockQueuesUntilReleased(t *testing.T) {
	path := filepath.Join(t.TempDir(), "write.lock")
	release, err := Write(context.Background(), path, Owner{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	waiting := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		next, err := Write(ctx, path, Owner{}, time.Second, func() { close(waiting) })
		if err == nil {
			next()
		}
		done <- err
	}()
	select {
	case <-waiting:
	case err := <-done:
		release()
		t.Fatalf("second writer did not queue: %v", err)
	case <-ctx.Done():
		release()
		t.Fatal(ctx.Err())
	}
	release()
	if err := <-done; err != nil {
		t.Fatalf("queued writer did not acquire released lock: %v", err)
	}
}

func TestLockReleaseIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "write.lock")
	first, err := Write(t.Context(), path, Owner{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	first()
	first()
	second, err := Write(t.Context(), path, Owner{}, 0, nil)
	if err != nil {
		t.Fatal("repeated release left the lock held", err)
	}
	defer second()
	first()
	status, err := Inspect(path)
	if err != nil || !status.Held || status.Owner == nil {
		t.Fatal("stale release disturbed the current holder", status, err)
	}
	if _, err := Write(t.Context(), path, Owner{}, 0, nil); err == nil {
		t.Fatal("stale release unlocked the current holder")
	}
}

func TestLockReleasedWhenProcessExits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "write.lock")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLockProcess$")
	child.Env = append(os.Environ(), "GRMPS_LOCK_HELPER="+path)
	if output, err := child.CombinedOutput(); err != nil {
		t.Fatalf("lock holder failed: %v; %s", err, output)
	}
	release, err := Write(ctx, path, Owner{}, 0, nil)
	if err != nil {
		t.Fatalf("exited process left its lock held: %v", err)
	}
	release()
}

func TestLockProcess(t *testing.T) {
	if path := os.Getenv("GRMPS_LOCK_HELPER"); path != "" {
		if _, err := Write(context.Background(), path, Owner{}, 0, nil); err != nil {
			t.Fatal(err)
		}
		// Leave the file open and locked; the OS must release it on process exit.
		os.Exit(0)
	}
}

func TestLockQueuesWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "write.lock")
	release, err := Write(context.Background(), path, Owner{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(release)
	defer release()
	waited := 0
	if _, err := Write(context.Background(), path, Owner{}, 20*time.Millisecond, func() { waited++ }); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "nothing was written") || waited != 1 {
		t.Fatalf("second writer did not wait for the lock: %v, waited=%d", err, waited)
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		release()
	}()
	second, err := Write(context.Background(), path, Owner{}, time.Second, nil)
	if err != nil {
		t.Fatalf("lock was not handed over: %v", err)
	}
	second()
}

func TestLockStatusWithholdsMalformedOwnerMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "write.lock")
	release, err := Write(t.Context(), path, Owner{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if status, err := Inspect(path); err != nil || !status.MetadataAvailable || status.Owner == nil {
		t.Fatal("valid owner metadata unavailable", status, err)
	}
	valid, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		strings.Replace(string(valid), `{`, `{"run_id":"ignored",`, 1),
		strings.Replace(string(valid), `{`, "{\"future\":\"\xff\",", 1),
		string(valid) + `{}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		status, err := Inspect(path)
		if err != nil || !status.Held || status.Owner != nil || status.MetadataAvailable {
			t.Fatal("malformed owner metadata reported as trustworthy", status, err)
		}
	}
}
