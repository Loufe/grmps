package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestOCRSupportsNativeSynchronousAndJobResults(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"synchronous text", "queued text", "queued data", "queued boxes", "queued hocr", "changed original", "failed job"} {
		t.Run(mode, func(t *testing.T) {
			var posts, reads atomic.Int32
			text := "  Transcript: café 界\n second line \n\n"
			format := "string"
			if strings.HasSuffix(mode, "data") {
				format = "data"
			}
			if strings.HasSuffix(mode, "boxes") {
				format = "boxes"
			}
			if strings.HasSuffix(mode, "hocr") {
				format = "hocr"
			}
			fake, base := ocrServer(t, "eng", "deu")
			fake.Override("GET /api/media/abc", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if reads.Add(1) == 2 && mode == "changed original" {
					fake.Seed(t, "media", resource.Object{"handle": "abc", "gramps_id": "O1", "mime": "image/png", "path": "original.png", "checksum": "changed"})
				}
				next(w, r)
			})
			fake.Override("POST /api/media/abc/ocr", func(w http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
				posts.Add(1)
				if r.URL.Query().Get("lang") != "eng+deu" || r.URL.Query().Get("format") != format {
					t.Error("native OCR options changed", r.URL.Query())
				}
				if mode == "synchronous text" {
					w.Header().Set("Content-Type", "text/plain")
					testcheck.Check(t).Result(fmt.Fprint(w, text))
				} else {
					w.Header().Set("Content-Type", "application/json")
					testcheck.Check(t).Result(fmt.Fprint(w, `{"task":{"id":"t1"}}`))
				}
			})
			fake.Override("GET /api/tasks/t1", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
				result := resource.Object{"task_id": "t1", "state": "SUCCESS", "result_object": text}
				if format == "data" || format == "boxes" {
					result["result_object"] = map[string]any{"text": []string{"café"}, "value": json.Number("9007199254740993")}
				}
				if mode == "failed job" {
					result["state"], result["info"] = "FAILURE", "language engine failed"
				}
				w.Header().Set("Content-Type", "application/json")
				testcheck.Check(t).Error(json.NewEncoder(w).Encode(result))
			})
			destination := filepath.Join(t.TempDir(), "transcription")
			out, _, err := execute(t, "", append(base, "media", "ocr", "run", "handle:abc", "--lang", "eng+deu", "--ocr-format", format, "--output", destination)...)
			var result resource.Object
			if jsoninput.Decode([]byte(out), &result) != nil || posts.Load() != 1 {
				t.Fatal("OCR lost result or repeated dispatch", out, err, posts.Load())
			}
			if mode == "changed original" || mode == "failed job" {
				if err == nil || result["complete"] != false || result.Str("job_id") != "t1" {
					t.Fatal("OCR failure lost job identity", out, err)
				}
				if _, err := os.Stat(destination); !os.IsNotExist(err) {
					t.Fatal("failed OCR left output", err)
				}
				return
			}
			if err != nil || result["complete"] != true {
				t.Fatal("OCR did not complete", out, err)
			}
			content, _ := os.ReadFile(destination)
			if format == "data" || format == "boxes" {
				if !strings.Contains(string(content), "9007199254740993") {
					t.Fatal("structured OCR result lost exact numbers", string(content))
				}
			} else if string(content) != text {
				t.Fatal("OCR changed whitespace/Unicode", string(content))
			}
			if _, _, err := execute(t, "", append(base, "media", "ocr", "run", "handle:abc", "--lang", "eng", "--output", destination)...); err == nil || posts.Load() != 1 {
				t.Fatal("existing output dispatched another job", err, posts.Load())
			}
		})
	}
}

func TestOCRQueuedDispatchDoesNotTakeWriteLockOrPoll(t *testing.T) {
	t.Parallel()
	var posts atomic.Int32
	fake, base := ocrServer(t, "eng")
	fake.Override("POST /api/media/abc/ocr", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		posts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		testcheck.Check(t).Result(fmt.Fprint(w, `{"task":{"id":"t1"}}`))
	})
	release, err := lock.Write(t.Context(), testSharedWriteLockPath(t), lock.Owner{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	out, _, err := execute(t, "", append(base, "--lock-timeout", "0", "media", "ocr", "run", "handle:abc", "--lang", "eng")...)
	var result resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result.Str("job_id") != "t1" || result["complete"] != false || posts.Load() != 1 {
		t.Fatal("queued OCR did not return durable job identity", out, err, posts.Load())
	}
}

func TestOCRRejectsMalformedJobEnvelopesBeforePolling(t *testing.T) {
	t.Parallel()
	for _, body := range []string{`{"task":null}`, `{"task":{"id":123}}`, `{"task":{"id":"../job"}}`, `{"task":{"id":"bad\njob"}}`} {
		for _, wait := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/wait=%t", body, wait), func(t *testing.T) {
				var posts atomic.Int32
				fake, base := ocrServer(t, "eng")
				fake.Override("POST /api/media/abc/ocr", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
					posts.Add(1)
					w.Header().Set("Content-Type", "application/json")
					testcheck.Check(t).Result(fmt.Fprint(w, body))
				})
				_, _, err := execute(t, "", append(base, "media", "ocr", "run", "handle:abc", "--lang", "eng", fmt.Sprintf("--wait=%t", wait))...)
				if err == nil || !strings.Contains(err.Error(), "inspect native jobs") || posts.Load() != 1 {
					t.Fatal("OCR malformed envelope accepted or dispatched twice", err, posts.Load())
				}
			})
		}
	}
}

func TestOCRDiscoveryAndUnsupportedLanguagesDoNotDispatch(t *testing.T) {
	t.Parallel()
	_, server := ocrServer(t, "eng")
	base := append(slices.Clone(server), "media", "ocr")
	out, _, err := execute(t, "", append(append([]string{}, base...), "languages")...)
	if err != nil || !strings.Contains(out, `"languages":["eng"]`) {
		t.Fatal("OCR discovery incorrect", out, err)
	}
	for _, lang := range []string{"fra", "eng+eng", "eng+"} {
		if _, _, err := execute(t, "", append(append([]string{}, base...), "run", "handle:abc", "--lang", lang)...); err == nil {
			t.Fatal("unsupported language accepted", lang)
		}
	}
}

// ocrServer serves an OCR-capable tree holding media abc and fails requests
// outside reads of its metadata and media and the OCR endpoints the test
// overrides.
func ocrServer(t *testing.T, languages ...string) (*grampsfake.Server, []string) {
	t.Helper()
	fake, base := recordServer(t)
	fake.SetMetadata(resource.Object{"server": resource.Object{"ocr": true, "ocr_languages": languages}, "gramps_webapi": resource.Object{"version": schema.OpenAPIVersion}})
	fake.Seed(t, "media", resource.Object{"handle": "abc", "gramps_id": "O1", "mime": "image/png", "path": "original.png", "checksum": "original"})
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if call := r.Method + " " + r.URL.Path; !slices.Contains([]string{"GET /api/metadata/", "GET /api/metadata/server/", "GET /api/media/abc"}, call) {
			t.Errorf("OCR sent an unexpected request: %s", call)
			w.WriteHeader(500)
			return
		}
		next(w, r)
	})
	return fake, base
}
