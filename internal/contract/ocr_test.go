package contract_test

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestOCRContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	support := s.command(t, "", "media", "ocr", "languages")
	if support["available"] != true {
		t.Skip("native server has no optional Tesseract OCR installation")
	}
	languages, _ := support["languages"].([]any)
	if !slices.Contains(languages, any("eng")) {
		t.Skip("native server has no English OCR data")
	}
	file := filepath.Join(t.TempDir(), "recognition.png")
	writeOCRFixture(t, file)
	media := s.written(t, "", "media", "upload", file)
	before := s.stored(t, resource.Media, media.Str("handle"))
	result := s.command(t, "", "media", "ocr", "run", media.Str("gramps_id"), "--lang", "eng", "--wait")
	if result["complete"] != true || !strings.Contains(strings.ToUpper(result.Str("text")), "HELLO") {
		t.Fatal("native OCR did not recognize the fixture", result)
	}
	status := s.command(t, "", "server-job", "get", result.Str("job_id"))
	if status.Str("result_object") != result.Str("text") {
		t.Fatal("CLI changed the native transcription", status, result)
	}
	for _, format := range []string{"data", "boxes", "hocr"} {
		structured := s.command(t, "", "media", "ocr", "run", media.Str("handle"), "--lang", "eng", "--ocr-format", format, "--wait")
		if structured["complete"] != true || format == "hocr" && !strings.Contains(structured.Str("hocr"), "ocr_page") || format != "hocr" && structured.Obj("data") == nil {
			t.Fatal("native OCR format changed", format, structured)
		}
	}
	if len(s.stored(t, resource.Media, media.Str("handle"))["note_list"].([]any)) != len(before["note_list"].([]any)) {
		t.Fatal("OCR automatically wrote a transcription note")
	}
	note := s.command(t, result.Str("text"), "notes", "create", "--type", "Transcript", "--text", "@-", "--to", "media:"+media.Str("handle"), "--preformatted")
	if note["verified"] != true || len(s.stored(t, resource.Media, media.Str("handle"))["note_list"].([]any)) != 1 {
		t.Fatal("explicit transcription note write failed", note)
	}
}

func writeOCRFixture(t *testing.T, file string) {
	t.Helper()
	glyphs := map[rune][]string{
		'H': {"10001", "10001", "10001", "11111", "10001", "10001", "10001"},
		'E': {"11111", "10000", "10000", "11110", "10000", "10000", "11111"},
		'L': {"10000", "10000", "10000", "10000", "10000", "10000", "11111"},
		'O': {"01110", "10001", "10001", "10001", "10001", "10001", "01110"},
		'1': {"00100", "01100", "00100", "00100", "00100", "00100", "01110"},
		'2': {"01110", "10001", "00001", "00010", "00100", "01000", "11111"},
		'3': {"11110", "00001", "00001", "01110", "00001", "00001", "11110"},
	}
	img := image.NewRGBA(image.Rect(0, 0, 600, 140))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	for index, letter := range "HELLO 123" {
		for row, bits := range glyphs[letter] {
			for column, bit := range bits {
				if bit == '1' {
					rectangle := image.Rect(30+index*60+column*8, 35+row*8, 30+index*60+(column+1)*8, 35+(row+1)*8)
					draw.Draw(img, rectangle, image.NewUniform(color.Black), image.Point{}, draw.Src)
				}
			}
		}
	}
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(f.Close()) }()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
