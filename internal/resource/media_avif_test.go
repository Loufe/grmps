package resource

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestAVIFRenditionsPreserveAlphaAndHighDepth(t *testing.T) {
	for _, name := range []string{"alpha-444.avif", "yuv444-10.avif", "mono-12.avif"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", "avif", name))
			if err != nil {
				t.Fatal(err)
			}
			original, _, err := image.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "image/avif")
				testcheck.Check(t).Result(w.Write(data))
			}))
			t.Cleanup(server.Close)
			client, _, err := gramps.New(gramps.Config{URL: server.URL, Timeout: 30 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "synthetic-token"}}})
			if err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			result, err := DownloadMediaFile(t.Context(), client, MediaFileView{Variant: "preview", Size: 128}, "synthetic", "png", &output)
			if err != nil || result.MIME != "image/png" || result.SourceMIME != "image/avif" {
				t.Fatal("AVIF conversion failed", result, err)
			}
			got, err := png.Decode(bytes.NewReader(output.Bytes()))
			if err != nil || got.Bounds() != original.Bounds() {
				t.Fatal("PNG lost the native dimensions", err)
			}
			if name != "alpha-444.avif" && got.ColorModel() != color.NRGBA64Model && got.ColorModel() != color.RGBA64Model && got.ColorModel() != color.Gray16Model {
				t.Fatal("high-depth AVIF was reduced to eight bits", got.ColorModel())
			}
			transparent, precise := false, false
			for y := got.Bounds().Min.Y; y < got.Bounds().Max.Y; y++ {
				for x := got.Bounds().Min.X; x < got.Bounds().Max.X; x++ {
					want := color.NRGBA64Model.Convert(original.At(x, y)).(color.NRGBA64)
					actual := color.NRGBA64Model.Convert(got.At(x, y)).(color.NRGBA64)
					if actual != want {
						t.Fatal("PNG altered decoded color or alpha", x, y, actual, want)
					}
					transparent = transparent || actual.A != 65535
					precise = precise || actual.R%257 != 0 || actual.G%257 != 0 || actual.B%257 != 0
				}
			}
			if name == "alpha-444.avif" && !transparent || name != "alpha-444.avif" && !precise {
				t.Fatal("fixture did not exercise alpha or high-depth values", name)
			}
			output.Reset()
			if _, err := DownloadMediaFile(t.Context(), client, MediaFileView{Variant: "preview", Size: 128}, "synthetic", "native", &output); err != nil || !bytes.Equal(output.Bytes(), data) {
				t.Fatal("native AVIF download changed bytes", err)
			}
		})
	}
}

func TestAVIFDimensionBoundsMalformedPayloadAndCancellation(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "avif", "alpha-444.avif"))
	if err != nil {
		t.Fatal(err)
	}
	huge := bytes.Clone(data)
	ispe := bytes.Index(huge, []byte("ispe"))
	if ispe < 0 {
		t.Fatal("fixture has no dimension header")
	}
	binary.BigEndian.PutUint32(huge[ispe+8:], 1_000_000)
	binary.BigEndian.PutUint32(huge[ispe+12:], 1_000_000)
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"dimensions", huge, "decoded pixels"},
		{"truncated", data[:len(data)/2], "decode preview"},
		{"broken", []byte("\x00\x00\x00\x18ftypavif"), "decode preview dimensions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { testcheck.Check(t).Result(w.Write(tc.data)) }))
			t.Cleanup(server.Close)
			client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: 30 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "synthetic-token"}}})
			var output bytes.Buffer
			_, err := DownloadMediaFile(t.Context(), client, MediaFileView{Variant: "preview", Size: 128}, "synthetic", "png", &output)
			if err == nil || !strings.Contains(err.Error(), tc.want) || output.Len() != 0 {
				t.Fatal("unsafe AVIF produced output", output.Len(), err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := DownloadMediaFile(ctx, client, MediaFileView{Variant: "preview", Size: 128}, "synthetic", "png", &output); !errors.Is(err, context.Canceled) || output.Len() != 0 {
				t.Fatal("cancelled conversion produced output", err)
			}
		})
	}
}
