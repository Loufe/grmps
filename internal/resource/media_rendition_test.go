package resource

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestMediaPNGRenditionUsesImageBytes(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	img.Set(1, 1, color.NRGBA{R: 200, A: 128})
	var original bytes.Buffer
	if err := png.Encode(&original, img); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/media/abc/thumbnail/4" {
			t.Error("unexpected media path", r.URL)
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		testcheck.Check(t).Result(w.Write(original.Bytes()))
	}))
	defer server.Close()
	client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
	var output bytes.Buffer
	result, err := DownloadMediaFile(t.Context(), client, MediaFileView{Variant: "preview", Size: 4}, "abc", "png", &output)
	if err != nil {
		t.Fatal(err)
	}
	got, err := png.Decode(bytes.NewReader(output.Bytes()))
	if err != nil || got.Bounds() != img.Bounds() || got.At(1, 1) != img.At(1, 1) {
		t.Fatal("rendition changed image or transparency", got, err)
	}
	if result.MIME != "image/png" || result.SourceMIME != "application/octet-stream" || result.Bytes != int64(output.Len()) || result.SourceBytes != int64(original.Len()) {
		t.Fatal("incorrect rendition receipt", result)
	}
}

func TestMediaRenditionRejectsInvalidAndOversizedImages(t *testing.T) {
	var small bytes.Buffer
	if err := png.Encode(&small, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	huge := bytes.Clone(small.Bytes())
	binary.BigEndian.PutUint32(huge[16:20], 100_000)
	binary.BigEndian.PutUint32(huge[20:24], 100_000)
	binary.BigEndian.PutUint32(huge[29:33], crc32.ChecksumIEEE(huge[12:29]))
	for _, tc := range []struct {
		data []byte
		want string
	}{{[]byte("not an image"), "decode preview dimensions"}, {huge, "decoded pixels"}} {
		t.Run(tc.want, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { testcheck.Check(t).Result(w.Write(tc.data)) }))
			defer server.Close()
			client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
			var output bytes.Buffer
			_, err := DownloadMediaFile(t.Context(), client, MediaFileView{Variant: "preview", Size: 4}, "abc", "png", &output)
			if err == nil || !strings.Contains(err.Error(), tc.want) || output.Len() != 0 {
				t.Fatal("invalid image produced output", output.Len(), err)
			}
		})
	}
}

func TestMediaRenditionInputLimitCannotBeBypassedByCopy(t *testing.T) {
	var buffer renditionBuffer
	_, err := io.Copy(&buffer, io.LimitReader(zeroRenditionReader{}, MaxRenditionBytes+1))
	if err == nil || buffer.data.Len() > MaxRenditionBytes || !strings.Contains(err.Error(), "preview exceeds") {
		t.Fatal("conversion input limit bypassed", buffer.data.Len(), err)
	}
}

type zeroRenditionReader struct{}

func (zeroRenditionReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestMediaImageFormatValidation(t *testing.T) {
	for _, tc := range []struct{ variant, format string }{{"original", "png"}, {"tile", "png"}} {
		if err := ValidateMediaImageFormat(MediaFileView{Variant: tc.variant}, tc.format); err == nil {
			t.Fatal("invalid format accepted", tc)
		}
	}
}
