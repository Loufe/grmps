package endpoint

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestFaceCropAndSavedOriginal(t *testing.T) {
	raw := []json.Number{"10.5", "20", "30.5", "40"}
	region, err := faceCrop(raw)
	if err != nil || !reflect.DeepEqual(region, []int{8, 13, 34, 47}) {
		t.Fatal(region, err)
	}
	clamped, err := faceCrop([]json.Number{"-5", "0", "105", "100"})
	if err != nil || !reflect.DeepEqual(clamped, []int{0, 0, 100, 100}) {
		t.Fatal(clamped, err)
	}
	for _, bad := range [][]json.Number{{"1", "2"}, {"0", "0", "0", "1"}, {"1e999", "2", "3", "4"}} {
		if _, err := faceCrop(bad); err == nil {
			t.Fatal("accepted invalid detector result", bad)
		}
	}
	media := resource.Object{"handle": "m", "checksum": "sum", "path": "p", "mime": "image/png"}
	saved := FaceDetection{Handle: "m", Checksum: "sum", Path: "p", MIME: "image/png", Complete: true, Faces: []DetectedFace{{Index: 0, Region: region}}}
	if _, err := saved.ReviewedRegion(media, 0); err != nil {
		t.Fatal(err)
	}
	media["checksum"] = "new"
	if _, err := saved.ReviewedRegion(media, 0); err == nil {
		t.Fatal("accepted stale original")
	}
	if _, err := saved.ReviewedRegion(media, 1); err == nil {
		t.Fatal("accepted absent face")
	}
}
