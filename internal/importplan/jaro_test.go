package importplan

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"testing"
)

func TestJaroWinklerFloat32ReferenceValues(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		bits uint32
	}{
		{"", "", 0},
		{"a", "", 0},
		{"a", "a", 0x3f800000},
		{"a", "b", 0},
		{"ab", "ba", 0},            // The length-two matching window is zero.
		{"abc", "acb", 0x3f19999a}, // Retain prefix boosting below Jaro 0.7.
		{"MARTHA", "MARHTA", 0x3f760b60},
		{"Martha", "Mbrtha", 0x3f666666}, // The .90 surname boundary.
		{"Martha", "Mbctha", 0x3f4cccce},
		{"DWAYNE", "DUANE", 0x3f570a3e},
		{"DIXON", "DICKSONX", 0x3f50369d},
		{"abcdxxxx", "abcdyyyy", 0x3f4ccccd}, // Prefix boost is capped at four.
		{"\xff", "\xfe", 0x3f800000},         // Both decode to the replacement rune.
	} {
		if got := math.Float32bits(jaroWinklerSimilarity(tc.a, tc.b)); got != tc.bits {
			t.Errorf("%q/%q: bits %#x, want %#x", tc.a, tc.b, got, tc.bits)
		}
	}
}

func TestJaroWinklerMatchesHistoricalScores(t *testing.T) {
	// This digest was computed with go-edlib v1.7.0 before removing it. The
	// corpus exhausts short repeated/Unicode strings and matching-window edges,
	// with longer names, prefix limits and malformed UTF-8 in both directions.
	corpus := []string{"", "\xff", "\xfe", "MARTHA", "MARHTA", "Mbrtha", "Mbctha", "DWAYNE", "DUANE", "DIXON", "DICKSONX", "АБВГДЕ", "АБГВДЕ", "abcdxxxx", "abcdyyyy"}
	var words func(string, int)
	words = func(prefix string, remaining int) {
		if remaining == 0 {
			corpus = append(corpus, prefix)
			return
		}
		for _, r := range "abé中" {
			words(prefix+string(r), remaining-1)
		}
	}
	for n := 1; n <= 4; n++ {
		words("", n)
	}
	digest := sha256.New()
	for _, a := range corpus {
		for _, b := range corpus {
			var bits [4]byte
			binary.LittleEndian.PutUint32(bits[:], math.Float32bits(jaroWinklerSimilarity(a, b)))
			digest.Write(bits[:])
		}
	}
	if got := fmt.Sprintf("%x", digest.Sum(nil)); got != "54c8ac9159460e7b055b985d6e4742ef889eeaed84f86c8270f0f39b59fe0996" {
		t.Fatalf("scores differ from the 126,025 historical comparisons: %s", got)
	}
}

func TestGivenSimilarityThresholdUsesFloat32Precision(t *testing.T) {
	for _, tc := range []struct {
		given string
		want  float64
	}{
		{"a", .88},   // An initial reaches the exact float32 cutoff.
		{"axcde", 0}, // Jaro-Winkler rounds just below .88 for this pair.
		{"abxde", .893},
		{"xbcde", 0},
	} {
		score, _ := comparePersonNames(newPersonName("abcde", "Examford"), newPersonName(tc.given, "Examford"))
		if score != tc.want {
			t.Errorf("given %q: got %v, want %v", tc.given, score, tc.want)
		}
	}
}
