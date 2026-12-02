package job

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestResultURLsAndBinaryDestinationErrors(t *testing.T) {
	for _, value := range []string{"/api/media/archive/a.zip", "/api/exporters/ged/file/processed/a.ged", "/api/reports/ancestors/file/processed/a.pdf"} {
		if _, err := ResultRequest(namedObject{"url": value}); err != nil {
			t.Fatal("native artifact rejected", value, err)
		}
	}
	for _, value := range []string{"", "https://example.org/api/media/archive/a.zip", "//example.org/api/media/archive/a.zip", "/api/media/archive/../a.zip", "/api/media/archive/a.zip?jwt=token", "/api/media/archive/a.zip#fragment", "/api/people/abc", "/api/exporters/gramps/file", "/api/media/archive/a%2fb.zip"} {
		if _, err := ResultRequest(namedObject{"url": value}); err == nil {
			t.Fatal("unsafe or non-artifact URL accepted", value)
		}
	}
	requests := 0
	payload := []byte{0xff, 0, 10, 13, 0xfe}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != "GET" || r.URL.Path != "/api/media/archive/a.zip" {
			t.Error("wrong artifact route", r.Method, r.URL.Path)
		}
		testcheck.Check(t).Result(w.Write(payload))
	}))
	defer server.Close()
	client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
	runtime := Runtime{Client: client}
	var destination bytes.Buffer
	receipt, err := runtime.DownloadResult(t.Context(), namedObject{"url": "/api/media/archive/a.zip"}, &destination)
	if err != nil || !bytes.Equal(destination.Bytes(), payload) || receipt.Bytes != int64(len(payload)) || receipt.ResultURL != "/api/media/archive/a.zip" || requests != 1 {
		t.Fatal("binary artifact changed", receipt, err)
	}
	_, err = runtime.DownloadResult(t.Context(), namedObject{"url": "/api/media/archive/a.zip"}, failingWriter{})
	if !errors.Is(err, io.ErrClosedPipe) || requests != 2 {
		t.Fatal("destination failure lost", err)
	}
	if _, err = runtime.DownloadResult(t.Context(), namedObject{"url": "/api/media/archive/a.zip"}, nil); err == nil || requests != 2 {
		t.Fatal("nil destination consumed artifact", err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// namedObject is a named JSON object type, like a decoded record object.
type namedObject map[string]any
