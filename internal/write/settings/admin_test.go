package settings

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"github.com/Loufe/grmps/internal/write"
)

func adminTestKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, adminReviewKeySize)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	return key
}

func adminTestServer(t *testing.T) (gramps.Writer, *resource.Object, *int, *int) {
	t.Helper()
	state := resource.Object{"opaque": map[string]any{"exact": json.Number("9223372036854775807")}, "value": "before"}
	writes, status := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/users/-/" {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alice","role":5,"tree":"one"}`))
			return
		}
		if r.Method == "PUT" {
			writes++
			if status != 0 {
				w.WriteHeader(status)
				testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"PRIVATE_PASSWORD"}`))
				return
			}
			var next resource.Object
			if err := jsoninput.Decode(writetest.ReadBody(r), &next); err != nil {
				t.Fatal(err)
			}
			state = next
		}
		var value any = state
		if strings.HasPrefix(r.URL.Path, "/api/config/") {
			value = state["value"]
		}
		body, _ := resource.Encode(value)
		testcheck.Check(t).Result(w.Write(body))
	}))
	t.Cleanup(server.Close)
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"one","permissions":["EditTree","EditSettings"]}`))
	_, writer, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "header." + claims + ".signature"}}})
	return writer, &state, &writes, &status
}

func TestAdminSnapshotsUnknownFieldsNoopsAndStaleReviews(t *testing.T) {
	writer, state, writes, _ := adminTestServer(t)
	client := writer.Client()
	key := adminTestKey(t)
	input := AdminInput{Kind: "tree-config", Target: "-", Action: "edit", Patch: resource.Object{"theme": "dark"}}
	plan, err := prepareAdmin(t.Context(), client, input, key)
	if err != nil {
		t.Fatal(err)
	}
	(*state)["new_external_field"] = true
	_, err = applyReviewed(t, adminWrite(input, key), writer, plan)
	if err == nil || *writes != 0 {
		t.Fatal("stale review wrote", err)
	}
	plan, err = prepareAdmin(t.Context(), client, input, key)
	if err != nil {
		t.Fatal(err)
	}
	result, err := applyReviewed(t, adminWrite(input, key), writer, plan)
	if err != nil || !result.Outcome.Verified || state.Obj("opaque").Str("exact") != "9223372036854775807" || (*state)["new_external_field"] != true {
		t.Fatal("unknown state lost", err)
	}
	plan, err = prepareAdmin(t.Context(), client, input, key)
	if err != nil {
		t.Fatal(err)
	}
	result, err = applyReviewed(t, adminWrite(input, key), writer, plan)
	if err != nil || result.Outcome.Outcome != "unchanged" || *writes != 1 {
		t.Fatal("no-op dispatched", err)
	}
}

func TestAdminRejectionsAndUncertainErrorsNeverEchoCredentials(t *testing.T) {
	for _, code := range []int{403, 405, 500} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			writer, _, writes, status := adminTestServer(t)
			client := writer.Client()
			*status = code
			key := adminTestKey(t)
			input := AdminInput{Kind: "server-config", Target: "EMAIL_HOST_PASSWORD", Action: "set", Patch: resource.Object{"value": "PRIVATE_PASSWORD"}}
			plan, err := prepareAdmin(t.Context(), client, input, key)
			if err != nil {
				t.Fatal(err)
			}
			preview := plan.Preview("")
			encoded, _ := resource.Encode(preview)
			if strings.Contains(string(encoded), "PRIVATE_PASSWORD") {
				t.Fatal("preview leaked")
			}
			_, err = applyReviewed(t, adminWrite(input, key), writer, plan)
			var failure *write.OutcomeError
			if err == nil || !errors.As(err, &failure) || strings.Contains(err.Error(), "PRIVATE_PASSWORD") || *writes != 1 {
				t.Fatal("unsafe failure", err)
			}
			want := planmodel.Unchanged
			if code == 500 {
				want = planmodel.Uncertain
			}
			if failure.Result.Outcome != want {
				t.Fatal("wrong certainty", failure.Result)
			}
			encoded, _ = resource.Encode(failure.Details)
			if strings.Contains(string(encoded), "PRIVATE_PASSWORD") {
				t.Fatal("recovery leaked")
			}
		})
	}
}

func TestAdminExpectMismatchIsStaleReview(t *testing.T) {
	writer, _, writes, _ := adminTestServer(t)
	runtime := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
	options := AdminOptions{Input: AdminInput{Kind: "tree-config", Target: "-", Action: "edit", Patch: resource.Object{"theme": "dark"}}, Expect: strings.Repeat("0", 64)}
	_, err := Admin(t.Context(), runtime, options)
	var domain *fault.Error
	if !errors.As(err, &domain) || domain.Code != fault.StaleReviewCode || *writes != 0 {
		t.Fatal("expect mismatch was not a stale review", err)
	}
	options.Expect = "short"
	if _, err := Admin(t.Context(), runtime, options); !errors.As(err, &domain) || domain.Code != fault.InvalidInputCode {
		t.Fatal("malformed expect was not invalid input", err)
	}
}

func TestAdminCredentialReviewSurvivesRuntimeRestartAndRejectsChangedPassword(t *testing.T) {
	var stored resource.Object
	var dispatchedPassword string
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/users/-/" {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alice","role":5,"tree":"one"}`))
			return
		}
		if r.URL.Path != "/api/users/Synthetic/" {
			t.Error("unexpected administrative request", r.Method, r.URL.Path)
			w.WriteHeader(500)
			return
		}
		if r.Method == "POST" {
			writes++
			if err := jsoninput.Decode(writetest.ReadBody(r), &stored); err != nil {
				t.Error(err)
			}
			dispatchedPassword = stored.Str("password")
			delete(stored, "password")
			stored["name"], stored["tree"] = "Synthetic", "one"
		}
		if stored == nil {
			w.WriteHeader(404)
			return
		}
		body, _ := resource.Encode(stored)
		testcheck.Check(t).Result(w.Write(body))
	}))
	defer server.Close()
	_, writer, err := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "header.eyJ0cmVlIjoib25lIiwicGVybWlzc2lvbnMiOlsiQWRkVXNlciJdfQ.signature"}}})
	if err != nil {
		t.Fatal(err)
	}
	runtimeA := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
	options := AdminOptions{DryRun: true, Input: AdminInput{Kind: "user", Target: "Synthetic", Action: "create", Password: "synthetic-private-password", Patch: resource.Object{"email": "synthetic@example.invalid", "full_name": "Synthetic User", "role": json.Number("0")}}}
	preview, err := Admin(t.Context(), runtimeA, options)
	if err != nil {
		t.Fatal(err)
	}
	runtimeB := write.NewRuntime(writer, runtimeA.LockPath)
	repeated, err := Admin(t.Context(), runtimeB, options)
	if err != nil || writetest.Document(t, repeated.Value).Str("review_hash") != writetest.Document(t, preview.Value).Str("review_hash") || writes != 0 {
		t.Fatal("review did not survive a new runtime", err)
	}
	key, err := loadAdminReviewKey(t.Context(), runtimeA.LockPath)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := prepareAdmin(t.Context(), writer.Client(), options.Input, key)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := resource.Encode(plan)
	plainDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(options.Input.Password)))
	if err != nil || bytes.Contains(encoded, []byte(options.Input.Password)) || bytes.Contains(encoded, []byte(plainDigest)) || plan.Payload["password"] != nil {
		t.Fatal("serialized administrative plan contains password material", err)
	}
	options.DryRun, options.Expect = false, writetest.Document(t, preview.Value).Str("review_hash")
	password := options.Input.Password
	options.Input.Password += "-changed"
	var domain *fault.Error
	if _, err := Admin(t.Context(), runtimeB, options); !errors.As(err, &domain) || domain.Code != fault.StaleReviewCode || writes != 0 {
		t.Fatal("changed password was not rejected before dispatch", err, writes)
	}
	options.Input.Password = password
	result, err := Admin(t.Context(), runtimeB, options)
	if err != nil || !result.Outcome.Verified || writes != 1 || dispatchedPassword != password || plan.Payload["password"] != nil {
		t.Fatal("reviewed password was not dispatched exactly once", err, writes)
	}
	encoded, _ = resource.Encode(result)
	if bytes.Contains(encoded, []byte(password)) {
		t.Fatal("password leaked in the result")
	}
}

func TestAdminReviewBindsRedactedSettingsAndPrivateKey(t *testing.T) {
	writer, state, writes, _ := adminTestServer(t)
	client := writer.Client()
	(*state)["unrelated_secret"] = "original secret"
	key := adminTestKey(t)
	input := AdminInput{Kind: "tree-config", Target: "-", Action: "edit", Patch: resource.Object{"password": "synthetic-secret", "providers": []any{[]any{map[string]any{"client_secret": "synthetic-nested-secret"}}}}}
	plan, err := prepareAdmin(t.Context(), client, input, key)
	if err != nil {
		t.Fatal(err)
	}
	preview, _ := plan.Preview("").(adminPreview)
	encoded, _ := resource.Encode(preview)
	if preview.After.Str("password") != "[redacted]" || bytes.Contains(encoded, []byte("synthetic-nested-secret")) {
		t.Fatal("secret setting was not redacted", string(encoded))
	}
	other, err := prepareAdmin(t.Context(), client, input, adminTestKey(t))
	if err != nil {
		t.Fatal(err)
	}
	otherHash, _ := other.ReviewHash()
	if otherHash == preview.ReviewHash {
		t.Fatal("review was independent of its private key")
	}
	input.Patch["password"] = "different-secret"
	changed, err := prepareAdmin(t.Context(), client, input, key)
	if err != nil {
		t.Fatal(err)
	}
	changedHash, _ := changed.ReviewHash()
	if changedHash == preview.ReviewHash {
		t.Fatal("redacted setting change did not affect review")
	}
	input.Patch["password"] = "synthetic-secret"
	(*state)["unrelated_secret"] = "external change"
	if _, err := applyReviewed(t, adminWrite(input, key), writer, plan); err == nil || *writes != 0 {
		t.Fatal("changed secret state wrote before fresh review", err)
	}
	if _, err := (AdminPlan{}).ReviewHash(); err == nil {
		t.Fatal("unbound administrative plan accepted a default key")
	}
}

func TestAdminReviewKeyConcurrentPublicationAndInvalidFiles(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "state", "write.lock")
	keys := make(chan []byte, 8)
	problems := make(chan error, 8)
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			key, err := loadAdminReviewKey(t.Context(), lockPath)
			keys <- key
			problems <- err
		})
	}
	workers.Wait()
	close(keys)
	close(problems)
	for err := range problems {
		if err != nil {
			t.Fatal(err)
		}
	}
	var winner []byte
	for key := range keys {
		if winner == nil {
			winner = key
		} else if !bytes.Equal(winner, key) {
			t.Fatal("concurrent reviews used different keys")
		}
	}
	for _, value := range []string{"", "short", strings.Repeat("x", 33)} {
		path := filepath.Join(t.TempDir(), "write.lock")
		if err := os.WriteFile(path+".admin-review-key", []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadAdminReviewKey(t.Context(), path); err == nil {
			t.Fatal("invalid stored key was silently replaced")
		}
		if data, err := os.ReadFile(path + ".admin-review-key"); err != nil || string(data) != value {
			t.Fatal("invalid key was overwritten", err)
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(lockPath+".admin-review-key", 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := loadAdminReviewKey(t.Context(), lockPath); err == nil {
			t.Fatal("publicly readable key was accepted")
		}
	}
	if _, err := loadAdminReviewKey(t.Context(), ""); err == nil {
		t.Fatal("missing key location was accepted")
	}
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAdminReviewKey(t.Context(), filepath.Join(blocked, "write.lock")); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatal("key storage failure did not fail closed", err)
	}
}

func TestAdminPatchChecksOnlyServerGaps(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		input AdminInput
		valid bool
	}{
		{AdminInput{Kind: "user", Action: "edit", Patch: resource.Object{"role": json.Number("5"), "unknown": true}}, true},
		{AdminInput{Kind: "user", Action: "create", Patch: resource.Object{"name_new": "-"}}, true},
		{AdminInput{Kind: "user", Action: "edit", Patch: resource.Object{"name_new": ""}}, true},
		{AdminInput{Kind: "tree", Action: "edit", Patch: resource.Object{"name": "", "min_role_ai": json.Number("9")}}, true},
		{AdminInput{Kind: "tree", Action: "create", Patch: resource.Object{"quota_people": json.Number("10")}}, true},
		{AdminInput{Kind: "user", Action: "edit", Patch: resource.Object{"role": "5"}}, false},
		{AdminInput{Kind: "user", Action: "edit", Patch: resource.Object{"role": json.Number("1.9")}}, false},
		{AdminInput{Kind: "user", Action: "edit", Patch: resource.Object{"role": json.Number("6")}}, false},
		{AdminInput{Kind: "tree", Action: "edit", Patch: resource.Object{"min_role_ai": json.Number("1e0")}}, false},
		{AdminInput{Kind: "tree", Action: "edit", Patch: resource.Object{"quota_media": json.Number("-1")}}, true},
		{AdminInput{Kind: "tree", Action: "edit", Patch: resource.Object{"quota_media": json.Number("1.5")}}, false},
		{AdminInput{Kind: "tree", Action: "create", Patch: resource.Object{"name": "Tree", "min_role_ai": json.Number("1")}}, false},
		{AdminInput{Kind: "tree", Action: "create", Patch: resource.Object{"name": " "}}, false},
		// Creation drops quotas and min_role_ai unless a quota is nonzero.
		{AdminInput{Kind: "tree", Action: "create", Patch: resource.Object{"name": "Tree", "quota_people": json.Number("0")}}, false},
		{AdminInput{Kind: "tree", Action: "create", Patch: resource.Object{"name": "Tree", "quota_people": json.Number("0"), "quota_media": json.Number("5")}}, true},
		{AdminInput{Kind: "tree", Action: "create", Patch: resource.Object{"name": "Tree", "quota_people": json.Number("10"), "min_role_ai": json.Number("1")}}, true},
		{AdminInput{Kind: "tree", Action: "edit", Patch: resource.Object{"quota_people": json.Number("0")}}, true},
		// Tree names are stored and read back stripped, as one line.
		{AdminInput{Kind: "tree", Action: "edit", Patch: resource.Object{"name": " Tree "}}, false},
		{AdminInput{Kind: "tree", Action: "create", Patch: resource.Object{"name": "Tree "}}, false},
		{AdminInput{Kind: "tree", Action: "edit", Patch: resource.Object{"name": "Two\nlines"}}, false},
		{AdminInput{Kind: "tree", Action: "edit", Patch: resource.Object{"name": " "}}, true},
		{AdminInput{Kind: "user", Action: "edit", Patch: resource.Object{"tree": ""}}, false},
		{AdminInput{Kind: "user", Action: "edit", Patch: resource.Object{"name_new": " renamed"}}, false},
		{AdminInput{Kind: "user", Action: "edit", Patch: resource.Object{"name_new": json.Number("1")}}, false},
		{AdminInput{Kind: "user", Action: "edit", Patch: resource.Object{"password": "synthetic-secret"}}, false},
	} {
		if err := validateAdminPatch(tc.input); (err == nil) != tc.valid {
			t.Errorf("%v: got %v, want valid=%v", tc.input.Patch, err, tc.valid)
		}
	}
}
