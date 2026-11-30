package endpoint_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestOCRRuntimeReturnsOrWritesExactText(t *testing.T) {
	const text = "  Transcript: café 界\n second line \n\n"
	for _, mode := range []string{"inline", "writer", "short writer"} {
		t.Run(mode, func(t *testing.T) {
			var posts, reads atomic.Int32
			fake := grampsfake.New(t)
			fake.SetMetadata(resource.Object{"server": resource.Object{"ocr": true, "ocr_languages": []string{"eng"}}, "gramps_webapi": resource.Object{"version": "3.23.1"}})
			fake.Seed(t, "media", resource.Object{"handle": "abc", "gramps_id": "O1", "mime": "image/png", "path": "original.png", "checksum": "original"})
			fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if call := r.Method + " " + r.URL.Path; call != "GET /api/metadata/" {
					t.Error("unexpected OCR request", call)
					w.WriteHeader(500)
					return
				}
				next(w, r)
			})
			fake.Override("GET /api/media/abc", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				reads.Add(1)
				next(w, r)
			})
			fake.Override("POST /api/media/abc/ocr", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
				posts.Add(1)
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				testcheck.Check(t).Error(json.NewEncoder(w).Encode(text))
			})
			client := fake.Client()
			var output bytes.Buffer
			var writer io.Writer
			switch mode {
			case "writer":
				writer = &output
			case "short writer":
				writer = shortOCRWriter{}
			}
			result, err := endpoint.OCR(t.Context(), client, endpoint.OCROptions{Ref: "handle:abc", Language: "eng", Format: "string", NativeOptions: job.NativeOptions{MaxWait: time.Second, PollInterval: time.Millisecond}}, writer)
			if posts.Load() != 1 || reads.Load() != 2 || result == nil || !result.Complete {
				t.Fatal("OCR did not dispatch once and verify the original", result, err, posts.Load(), reads.Load())
			}
			if mode == "short writer" {
				if !errors.Is(err, io.ErrShortWrite) || result.Text == nil || *result.Text != text || result.Bytes != nil {
					t.Fatal("failed output lost the completed recognition", result, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if mode == "inline" && (result.Text == nil || *result.Text != text) || mode == "writer" && (output.String() != text || result.Text != nil || result.Bytes == nil || *result.Bytes != len(text)) {
				t.Fatal("OCR result changed exact text or output shape", result, output.String())
			}
		})
	}
}

type shortOCRWriter struct{}

func (shortOCRWriter) Write(data []byte) (int, error) { return len(data) - 1, nil }

func TestOCRRuntimeValidatesBeforeRequests(t *testing.T) {
	valid := endpoint.OCROptions{Ref: "handle:abc", Language: "eng", Format: "string", NativeOptions: job.NativeOptions{MaxWait: time.Second, PollInterval: time.Millisecond}}
	for _, invalid := range []func(*endpoint.OCROptions){
		func(options *endpoint.OCROptions) { options.Language = "" },
		func(options *endpoint.OCROptions) { options.MaxWait = 0 },
		func(options *endpoint.OCROptions) { options.PollInterval = 0 },
	} {
		options := valid
		invalid(&options)
		if result, err := endpoint.OCR(t.Context(), nil, options, nil); err == nil || result != nil {
			t.Fatal("invalid OCR options reached discovery", result, err)
		}
	}
}
