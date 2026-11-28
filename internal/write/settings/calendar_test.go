package settings

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"github.com/Loufe/grmps/internal/write"
)

func TestCalendarWorkflowPreservesPrivateCredentialAfterFailedReadback(t *testing.T) {
	var mu sync.Mutex
	active, writes := false, 0
	secret := "synthetic-one-time-secret"
	writer := writetest.Writer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/users/-/":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alice","tree":"one"}`))
		case "/api/" + endpoint.CalendarTokenPath:
			switch {
			case r.Method == "POST":
				writes++
				active = true
				testcheck.Check(t).Result(fmt.Fprintf(w, `{"active":true,"token":%q}`, secret))
			case active:
				w.WriteHeader(503)
				testcheck.Check(t).Result(fmt.Fprintf(w, `{"message":%q}`, secret))
			default:
				testcheck.Check(t).Result(fmt.Fprint(w, `{"active":false}`))
			}
		default:
			t.Errorf("unexpected calendar request %s", r.URL.Path)
		}
	})
	dir := t.TempDir()
	runtime := write.NewRuntime(writer, filepath.Join(dir, "write.lock"))
	options := CalendarTokenOptions{Action: "create", Output: filepath.Join(dir, "calendar.json")}
	options.DryRun = true
	preview, err := CalendarToken(t.Context(), runtime, options)
	if err != nil {
		t.Fatal(err)
	}
	options.DryRun, options.Expect = false, writetest.Document(t, preview.Value).Str("review_hash")
	result, err := CalendarToken(t.Context(), runtime, options)
	var failure *write.OutcomeError
	if !errors.As(err, &failure) || failure.Result.Outcome != "uncertain" || writetest.Document(t, result.Value)["credential_saved"] != true || writetest.Document(t, result.Value).Str("credential_output") != options.Output || strings.Contains(fmt.Sprint(result, err), secret) {
		t.Fatal("one-time credential was exposed or its recovery path was lost", result, err)
	}
	data, err := os.ReadFile(options.Output)
	if err != nil {
		t.Fatal("failed readback removed the one-time credential", err)
	}
	var credential endpoint.CalendarCredential
	if err := jsoninput.DecodeStrict(data, &credential); err != nil || credential.Token != secret || credential.Tree != "one" || credential.User != "Alice" {
		t.Fatal("private bound credential was corrupted", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if writes != 1 {
		t.Fatal("uncertain credential creation was repeated", writes)
	}
}
