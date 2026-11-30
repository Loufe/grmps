package settings

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

type syncTokenFixture struct {
	mu                 sync.Mutex
	tokens             []endpoint.SyncTokenInfo
	writes, rejectCode int
	lockPath           string
	writer             gramps.Writer
	// authorizations are the Authorization headers the server received.
	authorizations []string
}

const testSyncSecret = "synthetic-one-time-sync-secret"

func newSyncTokenFixture(t *testing.T) (*syncTokenFixture, write.Runtime) {
	t.Helper()
	f := &syncTokenFixture{tokens: []endpoint.SyncTokenInfo{{ID: 1, Label: "existing device", CreatedAt: "2026-01-01T00:00:00+00:00"}}, lockPath: filepath.Join(t.TempDir(), "write.lock")}
	writer := writetest.WriterWith(t, gramps.Tokens{Access: writetest.ScopedToken("one")}, func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.authorizations = append(f.authorizations, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/users/-/" {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Synthetic","tree":"one"}`))
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/"+endpoint.SyncTokenPath) {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if r.Method == "GET" {
			body, _ := resource.Encode(f.tokens)
			testcheck.Check(t).Result(w.Write(body))
			return
		}
		f.writes++
		if status, err := lock.Inspect(f.lockPath); err != nil || !status.Held {
			t.Error("sync token write did not hold the lock", status, err)
		}
		if f.rejectCode != 0 {
			w.WriteHeader(f.rejectCode)
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"message":%q}`, testSyncSecret))
			return
		}
		if r.Method == "POST" {
			f.tokens = append(f.tokens, endpoint.SyncTokenInfo{ID: 2, Label: "new device", CreatedAt: "2026-02-01T00:00:00+00:00"})
			w.WriteHeader(201)
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"id":2,"label":"new device","created_at":"2026-02-01T00:00:00+00:00","last_used_at":null,"token":%q}`, testSyncSecret))
			return
		}
		id, _ := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/"+endpoint.SyncTokenPath), "/"), 10, 64)
		remaining := []endpoint.SyncTokenInfo{}
		for _, token := range f.tokens {
			if token.ID != id {
				remaining = append(remaining, token)
			}
		}
		f.tokens = remaining
		w.WriteHeader(204)
	})
	f.writer = writer
	return f, write.NewRuntime(writer, f.lockPath)
}

func previewSyncOptions(t *testing.T, runtime write.Runtime, opts SyncTokenOptions) SyncTokenOptions {
	t.Helper()
	opts.DryRun = true
	preview, err := SyncToken(t.Context(), runtime, opts)
	if err != nil {
		t.Fatal(err)
	}
	opts.DryRun = false
	opts.Expect = writetest.Document(t, preview.Value).Str("review_hash")
	return opts
}

func TestSyncTokenLifecyclePreservesOtherDevicesAndSession(t *testing.T) {
	f, workflow := newSyncTokenFixture(t)
	opts := previewSyncOptions(t, workflow, SyncTokenOptions{Action: "create", Label: "new device", Output: filepath.Join(t.TempDir(), "device.json")})
	used := "2026-03-01T00:00:00+00:00"
	f.mu.Lock()
	f.tokens[0].LastUsedAt = &used
	f.mu.Unlock()
	result, err := SyncToken(t.Context(), workflow, opts)
	if err != nil || !result.Outcome.Verified || writetest.Document(t, result.Value).Str("id") != "2" || strings.Contains(fmt.Sprint(result, err), testSyncSecret) {
		t.Fatal("sync creation failed or leaked a secret", result, err)
	}
	data, err := os.ReadFile(opts.Output)
	if err != nil {
		t.Fatal(err)
	}
	var credential gramps.Tokens
	if jsoninput.DecodeStrict(data, &credential) != nil || credential.Sync != testSyncSecret || credential.Access != "" || credential.Refresh != "" {
		t.Fatal("private credential is not importable")
	}
	if info, err := os.Stat(opts.Output); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("credential is not private", err)
	}
	revoke := previewSyncOptions(t, workflow, SyncTokenOptions{Action: "revoke", ID: 2})
	result, err = SyncToken(t.Context(), workflow, revoke)
	if err != nil || !result.Outcome.Verified || result.Outcome.Outcome != "deleted" {
		t.Fatal("selected revocation failed", result, err)
	}
	tokens, err := endpoint.SyncTokens(t.Context(), workflow.Client())
	f.mu.Lock()
	defer f.mu.Unlock()
	login := slices.Repeat([]string{"Bearer " + writetest.ScopedToken("one")}, len(f.authorizations))
	if err != nil || len(tokens) != 1 || tokens[0].ID != 1 || tokens[0].LastUsedAt == nil || *tokens[0].LastUsedAt != used || len(login) == 0 || !slices.Equal(f.authorizations, login) {
		t.Fatal("other device or login session changed", err)
	}
}

func TestSyncTokenRejectsStaleStateAndExistingDestinationsBeforeDispatch(t *testing.T) {
	f, workflow := newSyncTokenFixture(t)
	opts := previewSyncOptions(t, workflow, SyncTokenOptions{Action: "create", Label: "new device", Output: filepath.Join(t.TempDir(), "device.json")})
	if err := os.WriteFile(opts.Output, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := SyncToken(t.Context(), workflow, opts); err == nil {
		t.Fatal("existing credential overwritten")
	}
	plan, err := prepareSyncToken(t.Context(), workflow.Client(), "revoke", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.tokens[0].Label = "outside edit"
	f.mu.Unlock()
	if _, err := applyReviewed(t, syncTokenWrite(SyncTokenOptions{Action: "revoke", ID: 1}), f.writer, plan); err == nil {
		t.Fatal("stale locked plan dispatched")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writes != 0 {
		t.Fatal("failed preflight wrote", f.writes)
	}
}

func TestSyncTokenDefiniteRejectionKeepsNoCredentialAndRedactsResponse(t *testing.T) {
	f, workflow := newSyncTokenFixture(t)
	opts := previewSyncOptions(t, workflow, SyncTokenOptions{Action: "create", Label: "new device", Output: filepath.Join(t.TempDir(), "device.json")})
	f.mu.Lock()
	f.rejectCode = 409
	f.mu.Unlock()
	_, err := SyncToken(t.Context(), workflow, opts)
	if err == nil || strings.Contains(err.Error(), testSyncSecret) {
		t.Fatal("rejection leaked a response secret", err)
	}
	if _, err := os.Stat(opts.Output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("definite rejection kept a credential file", err)
	}
}

func TestSyncTokenValidatesBeforeNetwork(t *testing.T) {
	for _, opts := range []SyncTokenOptions{{Action: "create", Label: "new device", Output: "-", DryRun: true}, {Action: "create", Label: "invalid \xff", Output: "device.json", DryRun: true}, {Action: "revoke", ID: 1}, {Action: "revoke", ID: 1, Expect: "bad"}} {
		if _, err := SyncToken(t.Context(), write.Runtime{}, opts); err == nil {
			t.Fatal("invalid options accepted", opts)
		}
	}
}

func TestSyncTokenLeavesLabelContentToTheServer(t *testing.T) {
	// The server stores any nonempty label it can strip (access_tokens.py:226-228).
	if err := (SyncTokenOptions{Action: "create", Label: "two\nlines\x00", Output: "device.json"}).Validate(); err != nil {
		t.Fatal("label content refused before the server", err)
	}
}

func TestSyncTokenAmbiguousFailureIsUncertainAndNotRepeated(t *testing.T) {
	f, workflow := newSyncTokenFixture(t)
	opts := previewSyncOptions(t, workflow, SyncTokenOptions{Action: "revoke", ID: 1})
	f.mu.Lock()
	f.rejectCode = 503
	f.mu.Unlock()
	_, err := SyncToken(t.Context(), workflow, opts)
	var uncertain *write.OutcomeError
	if !errors.As(err, &uncertain) || uncertain.Result.Outcome != "uncertain" || strings.Contains(err.Error(), testSyncSecret) {
		t.Fatal("ambiguous server failure was not reported as uncertain", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writes != 1 {
		t.Fatal("ambiguous revocation was repeated", f.writes)
	}
}
