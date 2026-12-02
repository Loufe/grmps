package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestFaceDetectionAndChangedOriginal(t *testing.T) {
	t.Parallel()
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			fake, base := recordServer(t)
			fake.SetMetadata(resource.Object{"server": map[string]any{"face_detection": true}, "gramps_webapi": map[string]any{"version": grampsfake.APIVersion}})
			fake.SeedJSON(t, "media", `{"handle":"m","gramps_id":"O1","checksum":"sum","path":"p","mime":"image/png"}`)
			fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","primary_name":{"first_name":"Synthetic"},"media_list":[{"ref":"other"},{"ref":"m","rect":[1,2,3,4],"future":9007199254740993}]}`)
			fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if r.Method != "GET" {
					t.Error("detection wrote records")
					w.WriteHeader(500)
					return
				}
				next(w, r)
			})
			var reads atomic.Int32
			fake.Override("GET /api/media/m", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if reads.Add(1) == 3 && changed {
					fake.SeedJSON(t, "media", `{"handle":"m","gramps_id":"O1","checksum":"new","path":"p","mime":"image/png"}`)
				}
				next(w, r)
			})
			fake.Override("GET /api/media/m/face_detection", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
				testcheck.Check(t).Result(fmt.Fprint(w, `[[10.5,20,30.5,40]]`))
			})
			out, _, err := execute(t, "", append(base, "media", "faces", "detect", "handle:m")...)
			if changed {
				if err == nil {
					t.Fatal("accepted changed original", out)
				}
				return
			}
			if err != nil || !strings.Contains(out, `"detected_region":[10.5,20,30.5,40]`) || !strings.Contains(out, `"region":[8,13,34,47]`) || !strings.Contains(out, `"references":[{"type":"people","handle":"p","gramps_id":"I1","index":1,"reference":{"future":9007199254740993,"rect":[1,2,3,4],"ref":"m"}}]`) {
				t.Fatal(out, err)
			}
		})
	}
}

func TestFaceDetectionOutputDashWritesOnlyStdout(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SetMetadata(resource.Object{"server": map[string]any{"face_detection": true}, "gramps_webapi": map[string]any{"version": grampsfake.APIVersion}})
	fake.SeedJSON(t, "media", `{"handle":"m","gramps_id":"O1","checksum":"sum","path":"p","mime":"image/png"}`)
	fake.Override("GET /api/media/m/face_detection", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `[[10.5,20,30.5,40]]`))
	})
	if _, _, err := execute(t, "", append(slices.Clone(base), "--pretty", "media", "faces", "detect", "handle:m", "--output", "-")...); ExitCode(err) != ExitUsage {
		t.Fatal("formatted stdout accepted", err)
	}
	out, _, err := execute(t, "", append(slices.Clone(base), "media", "faces", "detect", "handle:m", "--output", "-")...)
	var detection resource.Object
	if err != nil || jsoninput.DecodeStrict([]byte(out), &detection) != nil || !strings.Contains(out, `"detected_region":[10.5,20,30.5,40]`) {
		t.Fatal("stdout is not the single detection document", out, err)
	}
	if _, err := os.Lstat("-"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("created a file named -", err)
	}
}

func TestFaceTagRetainsReferenceMetadataAndNoops(t *testing.T) {
	t.Parallel()
	fake, server := recordServer(t)
	fake.SeedJSON(t, "media", `{"handle":"m","checksum":"sum","path":"p","mime":"image/png"}`)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","primary_name":{"first_name":"Test"},"birth_ref_index":-1,"death_ref_index":-1,"event_ref_list":[],"media_list":[{"ref":"m","rect":[10,20,30,40],"citation_list":["c"],"attribute_list":[{"type":"Detail","value":"retained"}],"unknown":{"number":9007199254740993}}]}`)
	var puts atomic.Int32
	fake.Override("PUT /api/people/p", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		puts.Add(1)
		next(w, r)
	})
	base := append(slices.Clone(server), "media", "faces", "tag", "handle:m", "--person", "handle:p")
	out, _, err := execute(t, "", append(append([]string{}, base...), "--region", "11,21,31,41", "--replace-region", "10,20,30,40")...)
	if err != nil || puts.Load() != 1 {
		t.Fatal(out, err, puts.Load())
	}
	data, _ := resource.Encode(fake.Record(resource.People, "p"))
	if !bytes.Contains(data, []byte("9007199254740993")) || !bytes.Contains(data, []byte("retained")) || !bytes.Contains(data, []byte(`"citation_list":["c"]`)) {
		t.Fatal("lost reference metadata", string(data))
	}
	out, _, err = execute(t, "", append(append([]string{}, base...), "--region", "11,21,31,41")...)
	if err != nil || puts.Load() != 1 || !strings.Contains(out, `"outcome":"unchanged"`) {
		t.Fatal("repeat wasn't a no-op", out, err, puts.Load())
	}
	saved := `{"handle":"m","checksum":"old","path":"p","mime":"image/png","complete":true,"faces":[{"index":0,"region":[11,21,31,41]}]}`
	if _, _, err := execute(t, saved, append(append([]string{}, base...), "--input", "@-", "--face", "0")...); err == nil || puts.Load() != 1 {
		t.Fatal("stale detection wrote", err, puts.Load())
	}
}
