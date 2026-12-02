package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestArtifactRejectsInvalidEnvelopesAndResultsBeforeObservation(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"reports", "exporters"} {
		for _, mode := range []string{"dispatch", "wait", "output"} {
			for _, body := range []string{`{"task":null}`, `{"task":{"id":123}}`, `{"task":{"id":"../job"}}`, `{"task":{"id":"bad\njob"}}`, `null`, `[] []`} {
				t.Run(kind+"/"+mode+"/"+body, func(t *testing.T) {
					var posts atomic.Int32
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Method != "POST" || r.URL.Path != "/api/"+kind+"/plugin/file" {
							t.Error("invalid artifact job was observed or downloaded", r.Method, r.URL.Path)
							w.WriteHeader(500)
							return
						}
						posts.Add(1)
						testcheck.Check(t).Result(fmt.Fprint(w, body))
					}))
					defer server.Close()
					client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "synthetic"}}})
					options := artifactOptions{ArtifactOptions: endpoint.ArtifactOptions{Kind: kind, ID: "plugin", NativeOptions: job.NativeOptions{Wait: mode == "wait", MaxWait: time.Second, PollInterval: time.Millisecond}}}
					if mode == "output" {
						options.output = filepath.Join(t.TempDir(), "artifact")
					}
					result, err := endpoint.Artifact(t.Context(), client, options.ArtifactOptions, func(_ context.Context) (url.Values, error) { return nil, nil }, func(fill func(io.Writer) error) error {
						return deliver(options.output, nil, fill)
					})
					if err == nil || result == nil || result.Complete || result.Downloaded || posts.Load() != 1 {
						t.Fatal("invalid artifact response accepted or dispatched twice", result, err, posts.Load())
					}
					if strings.Contains(body, `"task"`) && !strings.Contains(err.Error(), "inspect native jobs") {
						t.Fatal("malformed envelope lost recovery instruction", err)
					}
					if options.output != "" {
						if _, err := os.Stat(options.output); !os.IsNotExist(err) {
							t.Fatal("invalid response left output file", err)
						}
					}
				})
			}
		}
	}
}
