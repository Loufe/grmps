package write

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write/lock"
)

// offlineWriter is a Writer whose client is never contacted.
func offlineWriter() gramps.Writer {
	_, writer, _ := gramps.New(gramps.Config{URL: "http://127.0.0.1:1", Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion})
	return writer
}

// testSession acquires an unlimited session on writer under a private lock.
func testSession(t testing.TB, writer gramps.Writer) *Session {
	t.Helper()
	return limitedSession(t, writer, 0)
}

// limitedSession acquires a session on writer under a private lock that
// refuses more than maxRecordChanges record changes.
func limitedSession(t testing.TB, writer gramps.Writer, maxRecordChanges int) *Session {
	t.Helper()
	runtime := NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
	runtime.Limits = planmodel.PlanLimits{MaxRecordChanges: maxRecordChanges}
	session, err := runtime.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(session.Close)
	return session
}

func TestWriteSessionOwnsLockAndRejectsUseAfterRelease(t *testing.T) {
	fake := grampsfake.New(t)
	runtime := NewRuntime(fake.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	session, err := runtime.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if status, err := lock.Inspect(runtime.LockPath); err != nil || !status.Held {
		t.Fatal(status, err)
	}
	if _, err := runtime.Acquire(t.Context()); err == nil {
		t.Fatal("a second writer acquired the same lock")
	}
	session.Close()
	session.Close()
	if _, err := session.Execute(t.Context(), nil); err == nil {
		t.Fatal("released session accepted a write")
	}
	if _, err := (&Session{}).Execute(t.Context(), nil); err == nil {
		t.Fatal("zero session accepted a write")
	}
	if status, err := lock.Inspect(runtime.LockPath); err != nil || status.Held {
		t.Fatal(status, err)
	}
}
