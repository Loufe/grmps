package native

import (
	"errors"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/write"
)

func TestRawAPIClassifiesFailedSynchronousMutations(t *testing.T) {
	for _, tc := range []struct {
		status  int
		outcome planmodel.Status
	}{{http.StatusForbidden, "unchanged"}, {http.StatusInternalServerError, "uncertain"}} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		}))
		_, writer, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
		runtime := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
		session, err := runtime.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		_, err = RawAPI(t.Context(), session, gramps.Request{Method: "POST", Path: "people/", Body: []byte(`{"handle":"h1","gramps_id":"I1"}`)})
		session.Close()
		server.Close()
		var failure *write.OutcomeError
		if !errors.As(err, &failure) || failure.Result.Outcome != tc.outcome || writetest.Document(t, failure.Details)["fence"] != nil {
			t.Fatal("raw failure misclassified", tc.status, err)
		}
		if tc.outcome == "uncertain" && (len(failure.Result.Affected) != 1 || failure.Result.Affected[0].Handle != "h1" || failure.Result.Affected[0].Type != "person" || len(failure.Result.Recovery) != 1) {
			t.Fatal("uncertain raw failure lost its record", failure.Result)
		}
	}
}
