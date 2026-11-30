package contract_test

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/cli"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// This also supplies an API-level reproduction for an upstream report. All
// records and requests belong to the disposable server, including the direct
// typed PUT that demonstrates why the CLI must refuse these ordinary edits.
func TestNativePersonPUTVitalPreservationGap(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	observed, observer := observeNativeMutationEffects(t, s)
	tag := s.written(t, "", "tags", "create", "--name", "Review")
	for _, vital := range []string{"Birth", "Death"} {
		first := s.written(t, "", "events", "create", "--type", vital, "--date", "1900")
		second := s.written(t, "", "events", "create", "--type", vital, "--date", "1901")
		field := strings.ToLower(vital) + "_ref_index"
		for _, chosen := range []int{-1, 1} {
			t.Run(fmt.Sprintf("%s/%d", vital, chosen), func(t *testing.T) {
				input := resource.Object{"primary_name": map[string]any{"first_name": "Synthetic subject"}, "birth_ref_index": -1, "death_ref_index": -1, "event_ref_list": []any{map[string]any{"ref": first.Str("handle"), "role": "Primary", "private": true, "attribute_list": []any{map[string]any{"type": "Detail", "value": "Retain reference metadata"}}}, map[string]any{"ref": second.Str("handle"), "role": "Primary"}}}
				input[field] = chosen
				body, err := resource.Encode(input)
				if err != nil {
					t.Fatal(err)
				}
				// Creation accepts explicit indexes, unlike the subsequent PUT.
				response, err := s.writer.Do(t.Context(), gramps.Request{Method: "POST", Path: "people/", Body: body})
				var created []resource.Object
				if err != nil || jsoninput.Decode(response.Body, &created) != nil || len(created) != 1 {
					t.Fatal("typed person POST failed", err, string(response.Body))
				}
				person := created[0].Obj("new")
				before := s.stored(t, resource.People, person.Str("handle"))
				if before.Str(field) != fmt.Sprint(chosen) {
					t.Fatal("typed POST did not retain the fixture's explicit selection", before)
				}
				for _, edit := range [][]string{{"--gender", "male"}, {"--given", "Changed name"}, {"--add", "tag_list=" + tag.Str("handle")}} {
					observer.reset()
					var output, diagnostic bytes.Buffer
					args := append(slices.Clone(observed.base), "people", "edit", person.Str("handle"))
					err := cli.Run(t.Context(), "contract-test", append(args, edit...), cli.Streams{Out: &output, Err: &diagnostic}, s.env)
					observer.mu.Lock()
					writes := observer.writes
					observer.mu.Unlock()
					if err == nil || !strings.Contains(err.Error(), "would recalculate") || writes != 0 || !reflect.DeepEqual(before, s.stored(t, resource.People, person.Str("handle"))) {
						t.Fatal("unrelated edit bypassed refusal or changed the person", edit, err, writes, output.String())
					}
				}
				// Send the same complete record through the typed API, changing
				// only gender. The server silently overwrites the explicit index.
				put, err := resource.Clone(before)
				if err != nil {
					t.Fatal(err)
				}
				put["gender"] = 1
				body, err = resource.Encode(put)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.writer.Do(t.Context(), gramps.Request{Method: "PUT", Path: "people/" + person.Str("handle"), Body: body}); err != nil {
					t.Fatal(err)
				}
				after := s.stored(t, resource.People, person.Str("handle"))
				if after.Str(field) != "0" || after.Str("gender") != "1" {
					t.Fatal("pinned API no longer reproduces the index overwrite; review the CLI guard", after)
				}
				assertMutationPreservedFields(t, before, after, field, "gender")
			})
		}
	}
}
