package contract_test

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestMediaDownloadContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	var original bytes.Buffer
	if err := png.Encode(&original, image.NewRGBA(image.Rect(0, 0, 40, 20))); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "original.png")
	if err := os.WriteFile(file, original.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	media := s.written(t, "", "media", "upload", file)
	handle := media.Str("handle")
	before := s.stored(t, resource.Media, handle)
	if got := s.run(t, "", "media", "download", media.Str("gramps_id"), "--output", "-"); !bytes.Equal(got, original.Bytes()) {
		t.Fatal("native original bytes changed")
	}
	for _, args := range [][]string{{"preview", "--size", "30"}, {"thumbnail", "--size", "10", "--square"}, {"crop", "--region", "0,0,50,100"}, {"crop", "--region", "0,0,50,100", "--size", "10"}} {
		output := filepath.Join(t.TempDir(), "image.bin")
		receipt := s.command(t, "", append(append([]string{"media"}, args...), handle, "--output", output)...)
		if receipt.Str("bytes") == "0" || receipt.Str("bytes") == "" || receipt.Str("mime") != "image/avif" {
			t.Fatal("native image download failed", receipt)
		}
		// A filename is not format negotiation. Request a PNG explicitly and
		// decode it even when the destination has an unrelated extension.
		output = filepath.Join(t.TempDir(), "display.avif")
		receipt = s.command(t, "", append(append([]string{"media"}, args...), handle, "--image-format", "png", "--output", output)...)
		data, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil || img.Bounds().Dx() == 0 || receipt.Str("mime") != "image/png" || receipt.Str("source_mime") != "image/avif" || receipt.Str("bytes") != strconv.Itoa(len(data)) {
			t.Fatal("display-compatible PNG conversion failed", receipt, err)
		}
	}
	if !reflect.DeepEqual(before, s.stored(t, resource.Media, handle)) {
		t.Fatal("image reads changed media metadata")
	}
	if got := s.run(t, "", "media", "download", handle, "--output", "-"); !bytes.Equal(got, original.Bytes()) {
		t.Fatal("renditions changed the stored original")
	}
}
