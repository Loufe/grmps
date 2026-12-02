package cli

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestTypedMediaDownloadsPreserveBinaryAndDestinationErrors(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	payload := []byte{0xff, 0, 10, 13, 0xfe}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		requests++
		if r.URL.Path == "/api/media/abc" {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"handle":"abc","gramps_id":"O1","mime":"image/jpeg"}`))
			return
		}
		if r.URL.Path == "/api/media/abc/file" && r.URL.Query().Get("download") != "true" {
			t.Error("original download omitted attachment option")
		}
		w.Header().Set("Content-Type", "image/avif")
		testcheck.Check(t).Result(w.Write(payload))
	}))
	defer server.Close()
	base := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "media"}
	for _, command := range [][]string{{"download"}, {"preview", "--region", "10,20,80,90"}, {"thumbnail", "--square"}, {"crop", "--region", "10,20,80,90"}, {"crop", "--region", "10,20,80,90", "--size", "100"}} {
		args := append(append(append([]string{}, base...), command...), "handle:abc", "--output", "-")
		out, _, err := execute(t, "", args...)
		if err != nil || !bytes.Equal([]byte(out), payload) {
			t.Fatal("binary response changed", command, []byte(out), err)
		}
	}
	destination := filepath.Join(t.TempDir(), "original.bin")
	args := append(append([]string{}, base...), "download", "O1", "--output", destination)
	// The explicit handle avoids a separate ID lookup for this fixture.
	args[len(args)-3] = "handle:abc"
	out, _, err := execute(t, "", args...)
	var receipt resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &receipt) != nil || receipt.Str("bytes") != "5" || receipt.Str("output") != destination {
		t.Fatal("download receipt incorrect", out, err)
	}
	saved, _ := os.ReadFile(destination)
	if !bytes.Equal(saved, payload) {
		t.Fatal("saved bytes changed")
	}
	before := requests
	if _, _, err := execute(t, "", args...); err == nil || requests != before {
		t.Fatal("existing destination was overwritten or contacted server", err, requests, before)
	}
	for _, flags := range [][]string{{"preview", "handle:abc", "--size", "0"}, {"crop", "handle:abc", "--region", "80,0,10,100"}, {"crop", "handle:abc", "--region", "0,0,101,100"}} {
		if _, _, err := execute(t, "", append(append(append([]string{}, base...), flags...), "--output", "-")...); err == nil {
			t.Fatal("invalid image option accepted", flags)
		}
	}
	if _, _, err := execute(t, "", append(append([]string{}, base...), "download", "handle:abc", "--output", "-", "--pretty")...); err == nil || requests != before {
		t.Fatal("binary formatting accepted or invalid options contacted server", err)
	}
}

type failedBinaryWriter struct{ err error }

func (w failedBinaryWriter) Write([]byte) (int, error) { return 0, w.err }

func TestMediaDownloadReadFailuresRemovePartialFiles(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		if r.URL.Path == "/api/media/abc" {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"handle":"abc","gramps_id":"O1"}`))
			return
		}
		w.Header().Set("Content-Length", "100")
		testcheck.Check(t).Result(fmt.Fprint(w, "partial"))
	}))
	defer server.Close()
	client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
	destination := filepath.Join(t.TempDir(), "original.bin")
	view := resource.MediaFileView{Variant: "original"}
	to := func(output string, stdout io.Writer) deliverFunc {
		return func(fill func(io.Writer) error) error { return deliver(output, stdout, fill) }
	}
	if _, err := view.Download(t.Context(), client, "handle:abc", "", to(destination, nil)); err == nil {
		t.Fatal("truncated download accepted")
	}
	if _, err := os.Stat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial download retained", err)
	}
	_, err := view.Download(t.Context(), client, "handle:abc", "", to("-", failedBinaryWriter{io.ErrClosedPipe}))
	if !errors.Is(err, io.ErrClosedPipe) || strings.Contains(err.Error(), "uncertain") {
		t.Fatal("binary destination error lost or mislabeled as write", err)
	}
}

func TestMediaConvertedDownloadAndFailedConversionCleanup(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	// Black on the left, transparent on the right, as an RGBA rendition can be.
	picture := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	for y := range 2 {
		for x := range 2 {
			picture.Set(x, y, color.NRGBA{A: 255})
		}
	}
	var imageBytes bytes.Buffer
	if err := png.Encode(&imageBytes, picture); err != nil {
		t.Fatal(err)
	}
	payload := imageBytes.Bytes()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		requests++
		if r.URL.Path == "/api/media/abc" {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"handle":"abc","gramps_id":"O1","mime":"application/pdf"}`))
			return
		}
		w.Header().Set("Content-Type", "image/png")
		testcheck.Check(t).Result(w.Write(payload))
	}))
	defer server.Close()
	base := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "media", "preview", "handle:abc", "--image-format", "png", "--output"}
	output, _, err := execute(t, "", append(base, "-")...)
	if _, decodeErr := png.Decode(strings.NewReader(output)); err != nil || decodeErr != nil {
		t.Fatal("binary PNG stdout failed", err, decodeErr)
	}
	jpegArgs := append([]string{}, base...)
	jpegArgs[len(jpegArgs)-2] = "jpeg"
	output, _, err = execute(t, "", append(jpegArgs, "-")...)
	converted, decodeErr := jpeg.Decode(strings.NewReader(output))
	if err != nil || decodeErr != nil {
		t.Fatal("binary JPEG stdout failed", err, decodeErr)
	}
	// JPEG has no alpha: transparency is shown on white, not black.
	if black, _, _, _ := converted.At(0, 0).RGBA(); black>>8 > 100 {
		t.Fatal("opaque black lost", black>>8)
	}
	if white, _, _, _ := converted.At(3, 1).RGBA(); white>>8 < 200 {
		t.Fatal("transparency not shown on white", white>>8)
	}
	destination := filepath.Join(t.TempDir(), "image.avif")
	output, _, err = execute(t, "", append(base, destination)...)
	var receipt resource.Object
	if err != nil || jsoninput.Decode([]byte(output), &receipt) != nil || receipt.Str("mime") != "image/png" || receipt.Str("source_mime") != "image/png" {
		t.Fatal("PNG file receipt failed", output, err)
	}
	before := requests
	if _, _, err := execute(t, "", append(base, destination)...); err == nil || requests != before {
		t.Fatal("existing PNG destination was not refused before HTTP", err)
	}
	invalid := append([]string{}, base...)
	invalid[len(invalid)-2] = "webp"
	if _, _, err := execute(t, "", append(invalid, "-")...); err == nil || requests != before {
		t.Fatal("invalid format contacted server", err)
	}
	payload = []byte("invalid server image")
	destination = filepath.Join(t.TempDir(), "failed.png")
	if _, _, err := execute(t, "", append(base, destination)...); err == nil {
		t.Fatal("invalid server image accepted")
	}
	if _, err := os.Stat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed conversion left a partial file", err)
	}
}
