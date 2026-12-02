package endpoint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

type DetectedFace struct {
	Index          int           `json:"index"`
	DetectedRegion []json.Number `json:"detected_region"`
	Region         []int         `json:"region"`
}

// FaceReference is a record that refers to the image: the record, the
// position of the reference among its media references, and the reference.
type FaceReference struct {
	resource.RecordRef
	Index     int             `json:"index"`
	Reference resource.Object `json:"reference"`
}

type FaceDetection struct {
	Handle     string          `json:"handle"`
	GrampsID   string          `json:"gramps_id"`
	Checksum   string          `json:"checksum"`
	Path       string          `json:"path"`
	MIME       string          `json:"mime"`
	Faces      []DetectedFace  `json:"faces"`
	References []FaceReference `json:"references"`
	Complete   bool            `json:"complete"`
}

// faceCrop follows the UI's reviewed headshot suggestion: grow the detector
// box 15% horizontally and 37% vertically, then round and clamp percentages.
// The detector's unchanged coordinates remain available separately.
func faceCrop(raw []json.Number) ([]int, error) {
	if len(raw) != 4 {
		return nil, errors.New("face detector must return four coordinates")
	}
	v := make([]float64, 4)
	for i, n := range raw {
		value, err := n.Float64()
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, errors.New("face detector returned a nonfinite coordinate")
		}
		v[i] = value
	}
	if v[2] <= v[0] || v[3] <= v[1] {
		return nil, errors.New("face detector returned an empty or reversed rectangle")
	}
	w, h := v[2]-v[0], v[3]-v[1]
	v = []float64{v[0] - .15*w, v[1] - .37*h, v[2] + .15*w, v[3] + .37*h}
	region := make([]int, 4)
	for i, value := range v {
		region[i] = int(math.Max(0, math.Min(100, math.Floor(value+.5))))
	}
	if err := resource.ValidateMediaRegion(region); err != nil {
		return nil, err
	}
	return region, nil
}

func checkFaceOriginal(before resource.Object, current resource.Object) error {
	for _, field := range []string{"handle", "checksum", "path", "mime"} {
		if before.Str(field) != current.Str(field) {
			return fmt.Errorf("media %s changed; detect/review faces again before tagging", resource.Media.Kind().FieldLabel(field))
		}
	}
	return nil
}

func (d FaceDetection) SelectedRegion(index int) ([]int, error) {
	if !d.Complete || d.Handle == "" || d.Checksum == "" || d.Path == "" {
		return nil, errors.New("saved detection is incomplete or lacks original identity")
	}
	if index < 0 || index >= len(d.Faces) || d.Faces[index].Index != index {
		return nil, errors.New("--face must select an existing zero-based detection index")
	}
	region := d.Faces[index].Region
	if err := resource.ValidateMediaRegion(region); err != nil {
		return nil, err
	}
	return append([]int{}, region...), nil
}

func (d FaceDetection) ReviewedRegion(media resource.Object, index int) ([]int, error) {
	region, err := d.SelectedRegion(index)
	if err != nil {
		return nil, err
	}
	if err := checkFaceOriginal(resource.Object{"handle": d.Handle, "checksum": d.Checksum, "path": d.Path, "mime": d.MIME}, media); err != nil {
		return nil, fault.StaleReview(err)
	}
	return region, nil
}

// DetectFaces runs the server's face detection between two reads of the
// media original, since the response identifies the original only by its
// ETag header (server gap: no read snapshots).
func DetectFaces(ctx context.Context, client *gramps.Client, ref string) (FaceDetection, error) {
	metadata, err := ServerMetadata(ctx, client)
	if err != nil {
		return FaceDetection{}, err
	}
	available, ok := metadata.Obj("server")["face_detection"].(bool)
	if !ok || !available {
		return FaceDetection{}, fmt.Errorf("face detection is unavailable on this server (API %s); reviewed manual tagging remains available", metadata.Obj("gramps_webapi").Str("version"))
	}
	lookup := resource.NewLookup(client)
	media, err := lookup.Find(ctx, resource.Media, ref)
	if err != nil {
		return FaceDetection{}, err
	}
	if !strings.HasPrefix(media.Str("mime"), "image/") {
		return FaceDetection{}, errors.New("native face detection requires an image original")
	}
	result := FaceDetection{Handle: media.Str("handle"), GrampsID: media.Str("gramps_id"), Checksum: media.Str("checksum"), Path: media.Str("path"), MIME: media.Str("mime"), Faces: []DetectedFace{}, References: []FaceReference{}}
	response, err := client.Get(ctx, "media/"+url.PathEscape(result.Handle)+"/face_detection", nil)
	if err != nil {
		return result, err
	}
	var boxes [][]json.Number
	if err := jsoninput.DecodeStrict(response.Body, &boxes); err != nil {
		return result, err
	}
	if boxes == nil {
		return result, errors.New("face detector returned null instead of a region list")
	}
	for i, box := range boxes {
		region, err := faceCrop(box)
		if err != nil {
			return result, fmt.Errorf("face %d: %w", i, err)
		}
		result.Faces = append(result.Faces, DetectedFace{Index: i, DetectedRegion: box, Region: region})
	}
	refs, err := lookup.Incoming(ctx, resource.Media, result.Handle)
	if err != nil {
		return result, err
	}
	if err := lookup.BatchReferences(ctx, refs); err != nil {
		return result, err
	}
	owners, err := lookup.MediaOwners(ctx, result.Handle, refs)
	if err != nil {
		return result, err
	}
	for _, owner := range owners {
		for i, link := range owner.Links {
			ref := resource.RecordRef{Type: owner.Type.Name, Handle: owner.Handle, GrampsID: owner.Record.Str("gramps_id")}
			result.References = append(result.References, FaceReference{RecordRef: ref, Index: owner.Indexes[i], Reference: link})
		}
	}
	current, err := resource.Stored(ctx, client, resource.Media, result.Handle)
	if err != nil {
		return result, err
	}
	if err := checkFaceOriginal(media, current); err != nil {
		return result, fault.Conflict(err)
	}
	result.Complete = true
	return result, nil
}
