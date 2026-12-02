package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"github.com/Loufe/grmps/internal/write"
)

func TestMediaUploadReportsUncertaintyWhenInterruptedAfterDispatch(t *testing.T) {
	fake := grampsfake.New(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	lockPath := filepath.Join(t.TempDir(), "write.lock")
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/media/" {
			next(httptest.NewRecorder(), r)
			cancel()
			// Withhold the response until the client abandons the connection so cancellation cannot race an empty reply.
			<-r.Context().Done()
			return
		}
		next(w, r)
	})
	_, writer, err := gramps.New(gramps.Config{URL: fake.URL, Timeout: 5 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: grampsfake.Token}}})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "scan.txt")
	if err := os.WriteFile(file, []byte("original scan"), 0600); err != nil {
		t.Fatal(err)
	}
	runtime := write.NewRuntime(writer, lockPath)
	options := UploadOptions{File: file, Title: "Register page"}
	result, err := Upload(ctx, runtime, options)
	if !errors.Is(err, context.Canceled) || result.Outcome.Outcome != "uncertain" {
		t.Fatal("interruption lost its outcome", result, err)
	}
	if len(fake.Records(resource.Media)) != 1 || fake.Records(resource.Media)[0].Str("desc") != "" {
		t.Fatal("interrupted upload continued with metadata", fake.Records(resource.Media))
	}
	// Inspecting the server record supplies an explicit resume identity; cancellation never retries the upload.
	options.Resume = fake.Records(resource.Media)[0].Str("handle")
	if _, err := Upload(t.Context(), runtime, options); err != nil || len(fake.Records(resource.Media)) != 1 || fake.Records(resource.Media)[0].Str("desc") != options.Title {
		t.Fatal("explicit resume repeated the upload or lost metadata", err)
	}
}

func TestMediaIncompleteStagesAndResume(t *testing.T) {
	for _, stage := range []string{"readback", "file", "metadata", "attachment", "conflict"} {
		t.Run(stage, func(t *testing.T) {
			fake := grampsfake.New(t)
			fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","media_list":[],"future":"original"}`)
			lockPath := filepath.Join(t.TempDir(), "lock")
			var fail atomic.Bool
			fail.Store(true)
			overrideUploadStage(t, fake, stage, &fail)
			client, writer, err := gramps.New(gramps.Config{URL: fake.URL, Timeout: 5 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: grampsfake.Token}}})
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(t.TempDir(), "scan.pdf")
			body := []byte("%PDF-1.4 original scan")
			if err = os.WriteFile(file, body, 0600); err != nil {
				t.Fatal(err)
			}
			runtime := write.NewRuntime(writer, lockPath)
			options := UploadOptions{File: file, Title: "Scan", To: []string{"person:I1"}}
			failed, err := Upload(context.Background(), runtime, options)
			if err == nil || !strings.Contains(err.Error(), "--resume=media-1") {
				t.Fatalf("stage recovery missing: %v", err)
			}
			if stage == "attachment" {
				assertVerifiedUploadCreation(t, failed)
			}
			if len(fake.Records(resource.Media)) != 1 {
				t.Fatal("upload duplicated")
			}
			if stage == "file" && fake.Records(resource.Media)[0].Str("desc") != "" {
				t.Fatal("metadata sent before file verification")
			}
			if len(resource.List(fake.Record(resource.People, "p1")["media_list"])) != 0 {
				t.Fatal("failed stage attached media")
			}
			fail.Store(false)
			options.Resume = "media-1"
			if _, err = Upload(context.Background(), runtime, options); err != nil {
				t.Fatal(err)
			}
			if len(fake.Records(resource.Media)) != 1 || resource.List(fake.Record(resource.People, "p1")["media_list"])[0].Str("ref") != "media-1" {
				t.Fatal("resume duplicated or failed attachment")
			}
			if stage == "conflict" && fake.Record(resource.People, "p1").Str("future") != "intervening edit" {
				t.Fatal("intervening edit overwritten")
			}
			response, err := client.Get(context.Background(), "media/media-1/file", nil)
			if err != nil || !bytes.Equal(response.Body, body) {
				t.Fatal("original changed")
			}
		})
	}
}

func overrideUploadStage(t *testing.T, fake *grampsfake.Server, stage string, fail *atomic.Bool) {
	t.Helper()
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if fail.Load() {
			if stage == "readback" && r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/media/") && len(fake.Records(resource.Media)) > 0 {
				http.Error(w, "readback denied", http.StatusForbidden)
				return
			}
			if stage == "file" && strings.HasSuffix(r.URL.Path, "/file") {
				testcheck.Check(t).Result(fmt.Fprint(w, "corrupt file"))
				return
			}
			if stage == "metadata" && r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/api/media/") {
				http.Error(w, "metadata failed", 500)
				return
			}
			if stage == "attachment" && r.Method == "PUT" && r.URL.Path == "/api/people/p1" {
				http.Error(w, "attachment failed", 500)
				return
			}
			if stage == "conflict" && r.Method == "POST" && r.URL.Path == "/api/media/" {
				fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","media_list":[],"future":"intervening edit"}`)
			}
		}
		next(w, r)
	})
}

func assertVerifiedUploadCreation(t *testing.T, failed write.Result) {
	t.Helper()
	mediaEffects, mediaDiffs := 0, 0
	for _, record := range failed.Outcome.Affected {
		if record.Type == "media" {
			mediaEffects++
			if record.Outcome != "created" || !record.Verified || record.GrampsID == "" {
				t.Fatalf("verified upload creation effect lost %+v", failed)
			}
		}
	}
	for _, diff := range failed.Diff {
		if diff.Type == "media" {
			mediaDiffs++
			if diff.Action != "created" || diff.Uncertain {
				t.Fatalf("verified upload creation diff lost %+v", failed)
			}
		}
	}
	// The media creation is verified even while the attachment may still commit.
	if mediaEffects != 1 || mediaDiffs != 1 || failed.Outcome.Outcome != "uncertain" || failed.Outcome.Verified {
		t.Fatalf("incomplete attachments lost known media creation %+v", failed)
	}
}

func TestMediaUploadPreservesExistingAttachmentsAndLiteralHandles(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "media", `{"handle":"new-media","gramps_id":"O0","desc":"Existing original"}`)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","media_list":[{"ref":"new-media","rect":[],"note_list":[],"citation_list":[],"attribute_list":[],"private":true}],"future":{"handle":"new-media","media_list":[{"ref":"new-media"}],"number":9007199254740993}}`)
	before := fake.Record(resource.People, "p1")
	runtime := write.NewRuntime(fake.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	options := UploadOptions{File: writetest.OriginalFile(t, "A different original"), Title: "A second original", To: []string{"person:I1", "person:I1"}}
	result, err := Upload(t.Context(), runtime, options)
	if err != nil || !result.Outcome.Verified {
		t.Fatal(result, err)
	}
	after := fake.Record(resource.People, "p1")
	refs := resource.List(after["media_list"])
	if len(refs) != 2 || !reflect.DeepEqual(refs[0], resource.List(before["media_list"])[0]) || refs[1].Str("ref") == "new-media" || fake.Record(resource.Media, refs[1].Str("ref")) == nil {
		t.Fatal("upload replaced or duplicated an attachment", after)
	}
	if !reflect.DeepEqual(before["future"], after["future"]) || len(fake.Records(resource.Media)) != 2 {
		t.Fatal("upload changed unrelated metadata or media", after)
	}
	options.Resume = refs[1].Str("ref")
	resumed, err := Upload(t.Context(), runtime, options)
	if err != nil || resumed.Outcome.Outcome != "unchanged" || !reflect.DeepEqual(after, fake.Record(resource.People, "p1")) || len(fake.Records(resource.Media)) != 2 {
		t.Fatal("resume changed existing attachments", resumed, err)
	}
}
