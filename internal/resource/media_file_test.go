package resource

import "testing"

func TestMediaFileNativePaths(t *testing.T) {
	for _, tc := range []struct {
		view MediaFileView
		path string
	}{
		{MediaFileView{Variant: "original"}, "media/abc/file"},
		{MediaFileView{Variant: "preview", Size: 1600}, "media/abc/thumbnail/1600"},
		{MediaFileView{Variant: "thumbnail", Size: 200, Region: []int{10, 20, 80, 90}}, "media/abc/cropped/10/20/80/90/thumbnail/200"},
		{MediaFileView{Variant: "crop", Region: []int{10, 20, 80, 90}}, "media/abc/cropped/10/20/80/90"},
	} {
		path, _, err := tc.view.Path("abc")
		if err != nil || path != tc.path {
			t.Fatal("native media path changed", path, err)
		}
	}
	for _, value := range []string{"1,2,3", "1,2,3,4,5", "1.5,2,3,4", "-1,0,100,100", "0,0,100,101", "50,0,50,100", "0,80,100,20"} {
		if _, err := ParseMediaRegion(value); err == nil {
			t.Fatal("invalid region accepted", value)
		}
	}
}
