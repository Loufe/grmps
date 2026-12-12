package cli

import (
	"context"
	"errors"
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
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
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

func TestArtifactDeliveryReportsFailedFinalization(t *testing.T) {
	t.Parallel()
	server, posts, downloads := reportArtifactServer(t, "queued")
	defer server.Close()
	client, _, err := gramps.New(gramps.Config{URL: server.URL, Timeout: 5 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "synthetic"}}})
	testcheck.Require(t).Error(err)
	destination := filepath.Join(t.TempDir(), "report.pdf")
	claim := func(fill func(io.Writer) error) error {
		return deliver(destination, nil, func(w io.Writer) error {
			if err := fill(w); err != nil {
				return err
			}
			// Close the file after the transfer so Claim's finalization fails.
			return w.(*os.File).Close()
		})
	}
	const id = "report-job"
	native := job.NativeOptions{MaxWait: 5 * time.Second, PollInterval: time.Millisecond}
	want := job.Download{Bytes: int64(len("%PDF-unchanged\x00\xff")), MIME: "application/pdf", ResultURL: "/api/reports/summary/file/processed/file.pdf"}
	artifact, err := endpoint.Artifact(t.Context(), client, endpoint.ArtifactOptions{Kind: "reports", ID: "summary", NativeOptions: native}, func(ctx context.Context) (url.Values, error) {
		return endpoint.ReportQuery(ctx, client, "summary", resource.Object{"pid": "I1", "maxgen": "4"}, "en")
	}, claim)
	if !errors.Is(err, os.ErrClosed) || artifact == nil || artifact.JobID != id || artifact.State != string(job.Success) || !artifact.Complete || artifact.Artifact == nil || artifact.Downloaded || artifact.Download == nil || *artifact.Download != want {
		t.Fatal("failed destination lost generation or transfer details", artifact, err)
	}
	download, err := job.DownloadJob(t.Context(), client, job.DownloadJobOptions{ID: id, NativeOptions: native}, claim)
	if !errors.Is(err, os.ErrClosed) || download == nil || download.JobID != id || download.State != job.Success || download.Downloaded || download.Download == nil || *download.Download != want {
		t.Fatal("failed destination lost job or transfer details", download, err)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatal("failed destination retained a file", err)
	}
	if posts.Load() != 1 || downloads.Load() != 2 {
		t.Fatal("finalization failure repeated server work", posts.Load(), downloads.Load())
	}
	for _, document := range []output.Text{artifact, download} {
		var text strings.Builder
		document.RenderText(output.NewText(&text))
		if rendered := text.String(); !strings.Contains(rendered, "Downloaded: false") || !strings.Contains(rendered, want.ResultURL) {
			t.Fatal("text lost the destination failure or transfer details", rendered)
		}
	}
}
