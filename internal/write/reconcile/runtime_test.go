package reconcile

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestRuntimeReconciliationPreviewIsOffline(t *testing.T) {
	fake := grampsfake.New(t)
	father := "$father"
	plan, err := Prepare(t.Context(), fake.Client(), []planmodel.Operation{
		{Type: "person", Key: "father", Input: resource.Object{"primary_name": map[string]any{"first_name": "Father"}}},
		{Type: "family", Key: "household", Family: &planmodel.FamilyInput{Father: &father}},
		{Type: "note", Input: resource.Object{"type": "General", "text": map[string]any{"string": "Independent evidence"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	requests := len(fake.Requests())
	lockPath := filepath.Join(t.TempDir(), "unused.lock")
	runtime := write.Runtime{LockPath: lockPath}
	result, err := Run(t.Context(), runtime, path, Options{DryRun: true, ApplyOptions: ApplyOptions{BatchSize: 10}})
	value, _ := result.Value.(ApplyDryRun)
	if err != nil || value.NotesOrderedFirst != 1 || len(value.FamilySchedule) != 1 || value.Batching.BatchSize != 10 {
		t.Fatal("preview lost ordering/batching/scheduling", value, err)
	}
	for _, batch := range []int{0, 101} {
		if _, err := Run(t.Context(), runtime, "missing", Options{DryRun: true, ApplyOptions: ApplyOptions{BatchSize: batch}}); err == nil || !strings.Contains(err.Error(), "batch size") {
			t.Fatal("invalid batch reached workflow", err)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(original, after) || len(fake.Requests()) != requests {
		t.Fatal("offline preview changed the plan or contacted the server", err)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatal("preview created the write lock", err)
	}
}

type queueNotice struct {
	once    sync.Once
	waiting chan<- struct{}
}

func (n *queueNotice) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("Waiting for another grmps write")) {
		n.once.Do(func() { n.waiting <- struct{}{} })
	}
	return len(p), nil
}

func TestQueuedReconciliationReloadsUploadProgress(t *testing.T) {
	for _, uncertain := range []bool{false, true} {
		t.Run(fmt.Sprintf("uncertain=%t", uncertain), func(t *testing.T) {
			fake := grampsfake.New(t)
			grampsWriter := fake.Writer()
			client := grampsWriter.Client()
			lockPath := filepath.Join(t.TempDir(), "write.lock")
			if uncertain {
				fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
					if r.Method == http.MethodPost && r.URL.Path == "/api/media/" {
						next(httptest.NewRecorder(), r)
						http.Error(w, "response lost after commit", http.StatusInternalServerError)
						return
					}
					next(w, r)
				})
				var err error
				client, grampsWriter, err = gramps.New(gramps.Config{URL: fake.URL, Timeout: 5 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: grampsfake.Token}}})
				if err != nil {
					t.Fatal(err)
				}
			}
			path := prepareQueuedUpload(t, client)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			release, err := lock.Write(ctx, lockPath, lock.Owner{}, time.Second, nil)
			if err != nil {
				t.Fatal(err)
			}
			var unlock sync.Once
			defer unlock.Do(release)
			waiting := make(chan struct{}, 2)
			results := make(chan queuedReconciliationResult, 2)
			for range 2 {
				go func() {
					runtime := write.NewRuntime(grampsWriter, lockPath)
					runtime.LockTimeout, runtime.Diagnostics, runtime.Owner = time.Second*10, &queueNotice{waiting: waiting}, lock.Owner{Account: "alice"}
					value, err := Run(ctx, runtime, path, Options{ApplyOptions: ApplyOptions{BatchSize: 10}})
					results <- queuedReconciliationResult{value, err}
				}()
			}
			for range 2 {
				select {
				case <-waiting:
				case <-ctx.Done():
					t.Fatal("apply did not queue", ctx.Err())
				}
			}
			unlock.Do(release)
			unchanged := awaitQueuedReconciliations(t, ctx, results, uncertain)
			if status, err := lock.Inspect(lockPath); err != nil || status.Held {
				t.Fatal("runtime did not release the write lock", status, err)
			}
			if len(fake.Records(resource.Media)) != 1 {
				t.Fatalf("queued plan created %d media records; want one", len(fake.Records(resource.Media)))
			}
			attempts := 0
			for _, request := range fake.Requests() {
				if request.Method == http.MethodPost && request.Path == "/api/media/" {
					attempts++
				}
			}
			if attempts != 1 {
				t.Fatalf("upload attempts = %d; want one", attempts)
			}
			plan, err := Load(t.Context(), path)
			if err != nil || !plan.Uploads[0].Sent || plan.Uploads[0].Verified == uncertain {
				t.Fatalf("upload progress lost: %+v %v", plan.Uploads, err)
			}
			if !uncertain && (unchanged != 1 || plan.Results["scan"].Handle != fake.Records(resource.Media)[0].Str("handle")) {
				t.Fatal("second apply did not retain the verified identity", unchanged, plan.Results)
			}
		})
	}
}

type queuedReconciliationResult struct {
	value write.Result
	err   error
}

func prepareQueuedUpload(t *testing.T, client *gramps.Client) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "scan.txt")
	if err := os.WriteFile(file, []byte("original scan"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	input := fmt.Sprintf(`{"operations":[{"type":"media","key":"scan","upload":{"file":%q}}]}`, file)
	var request struct {
		Operations []planmodel.Operation `json:"operations"`
	}
	if err := jsoninput.DecodeStrict([]byte(input), &request); err != nil {
		t.Fatal(err)
	}
	plan, err := Prepare(t.Context(), client, request.Operations)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	return path
}

func awaitQueuedReconciliations(t *testing.T, ctx context.Context, results <-chan queuedReconciliationResult, uncertain bool) int {
	t.Helper()
	unchanged := 0
	for range 2 {
		select {
		case r := <-results:
			switch {
			case uncertain:
				if r.err == nil || !strings.Contains(r.err.Error(), "uncertain") {
					t.Fatalf("uncertain upload accepted: %v %v", r.value, r.err)
				}
			case r.err != nil:
				t.Fatal(r.err)
			case r.value.Outcome.Outcome == "unchanged":
				unchanged++
			}
		case <-ctx.Done():
			t.Fatal("queued apply did not finish", ctx.Err())
		}
	}
	return unchanged
}

// lockedPlans records the plan named by the write lock's owner while the fake
// server handles each request; an empty plan means none was recorded.
func lockedPlans(fake *grampsfake.Server, lockPath string) *[]string {
	plans := &[]string{}
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		plan := ""
		if status, err := lock.Inspect(lockPath); err == nil && status.Owner != nil {
			plan = status.Owner.Plan
		}
		*plans = append(*plans, plan)
		next(w, r)
	})
	return plans
}

// loadAndApply loads the saved plan and applies it like Run, under a private
// lock beside the plan bounded by the options' limits.
func loadAndApply(ctx context.Context, grampsWriter gramps.Writer, path string, options ApplyOptions) (planmodel.Reconciliation, planmodel.Outcome, error) {
	plan, err := Load(ctx, path)
	if err != nil {
		return plan, planmodel.Outcome{}, err
	}
	runtime := write.NewRuntime(grampsWriter, filepath.Join(filepath.Dir(path), "apply.lock"))
	runtime.Limits = options.Limits
	session, err := runtime.Acquire(ctx)
	if err != nil {
		return plan, planmodel.Outcome{}, err
	}
	defer session.Close()
	return applySavedReconciliation(ctx, session, path, plan, options)
}

// testSends covers the few sends of each test that applies through testWriter.
const testSends = 8

// testWriter acquires a session on client under a private lock and the
// Change that counts the plan's own sends.
func testWriter(t *testing.T, grampsWriter gramps.Writer) writer {
	t.Helper()
	session, err := write.NewRuntime(grampsWriter, filepath.Join(t.TempDir(), "write.lock")).Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(session.Close)
	change, err := session.Declare(testSends)
	if err != nil {
		t.Fatal(err)
	}
	return writer{session, change}
}
