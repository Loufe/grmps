package cli

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write"
)

func TestExplicitLinkOperationsResolveTargetsAndPreserveMetadata(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	seedListTargets(t, server)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","birth_ref_index":0,"death_ref_index":-1,"event_ref_list":[{"ref":"e1","role":"Primary","primary_future":9007199254740993},{"ref":"e1","role":"Witness","note_list":["n1"],"witness_future":"keep"}]}`)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth"}`)
	server.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2"}`)
	server.SeedJSON(t, "media", `{"handle":"m1","gramps_id":"O1"}`)
	args := append(slices.Clone(base), "people", "edit", "I1",
		"--link-replace", `event_ref_list={"match":{"ref":"E1","role":"Witness"},"value":{"role":"Informant","note_list":["N2"],"private":true}}`,
		"--link-add", `person_ref_list={"ref":"I2","rel":"Godparent","citation_list":["C1"]}`,
		"--link-add", `media_list={"ref":"O1","rect":[0,0,100,100],"citation_list":["C2"],"note_list":["N1"]}`)
	out, _, err := execute(t, "", append(args, "--dry-run")...)
	if err != nil || !strings.Contains(out, `"dry_run":true`) || len(mutations(server.Requests())) != 0 {
		t.Fatalf("link preview failed or wrote: %s, %v", out, err)
	}
	if _, _, err := execute(t, "", args...); err != nil {
		t.Fatal(err)
	}
	stored := server.Record(resource.People, "p1")
	events := resource.List(stored["event_ref_list"])
	if len(events) != 2 || events[0].Str("primary_future") != "9007199254740993" || events[1].Str("role") != "Informant" || events[1].Str("witness_future") != "keep" || !reflect.DeepEqual(events[1]["note_list"], []any{"n2"}) || resource.List(stored["person_ref_list"])[0].Str("ref") != "p2" || resource.List(stored["media_list"])[0].Str("ref") != "m1" {
		t.Fatalf("wrong link or lost metadata: %v", stored)
	}
	start := len(server.Requests())
	if _, _, err := execute(t, "", append(base, "people", "edit", "I1", "--link-remove", `event_ref_list={"ref":"E1"}`)...); err == nil || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatalf("ambiguous selector sent a write: %v", err)
	}
	remove := append(slices.Clone(base), "people", "edit", "I1", "--link-remove", `event_ref_list={"ref":"E1","role":"Informant"}`)
	if _, _, err := execute(t, "", remove...); err != nil {
		t.Fatal(err)
	}
	start = len(server.Requests())
	if _, _, err := execute(t, "", remove...); err != nil || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatalf("absent removal wrote: %v", err)
	}
}

func TestRepositoryAndPlaceLinksWithoutCobra(t *testing.T) {
	t.Parallel()
	server := grampsfake.New(t)
	server.SeedJSON(t, "repositories", `{"handle":"r1","gramps_id":"R1"}`)
	server.SeedJSON(t, "places", `{"handle":"l1","gramps_id":"P1","placeref_list":[]}`)
	server.SeedJSON(t, "places", `{"handle":"l2","gramps_id":"P2"}`)
	runtime := write.NewRuntime(server.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	options := write.MutationInput{Kind: resource.Sources, Sets: []string{"title=Register"}, LinkAdds: []string{`reporef_list={"ref":"R1","media_type":"Book","call_number":"A 12"}`}}
	mutation, err := options.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Mutate(context.Background(), mutation)
	if err != nil || resource.List(result.Record["reporef_list"])[0].Str("ref") != "r1" {
		t.Fatalf("repository link failed: %v, %v", result, err)
	}
	if !reflect.DeepEqual(server.Record(resource.Sources, result.Record.Str("handle")), result.Record) {
		t.Fatal("runner did not return the stored record")
	}
	options.Ref, options.Sets = result.Record.Str("handle"), nil
	start := len(server.Requests())
	mutation, err = options.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Mutate(context.Background(), mutation); err != nil || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatalf("repeated repository link wrote: %v", err)
	}
	mutation, err = (write.MutationInput{Kind: resource.Places, Ref: "P1", LinkAdds: []string{`placeref_list={"ref":"P2","date":"before 1900"}`}}).Prepare()
	if err != nil {
		t.Fatal(err)
	}
	result, err = runtime.Mutate(context.Background(), mutation)
	if err != nil || resource.List(result.Record["placeref_list"])[0].Str("ref") != "l2" || dates.DateText(resource.List(result.Record["placeref_list"])[0].Obj("date")) != "before 1900" {
		t.Fatalf("place reference failed: %v, %v", result, err)
	}
}

func TestLinkFailuresStopBeforeWriting(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","birth_ref_index":0,"event_ref_list":[{"ref":"e1","role":"Primary"}]}`)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1"}`)
	for _, flags := range [][]string{
		{"--link-remove", `event_ref_list={"ref":"E1","role":"Primary"}`},
		{"--link-replace", `event_ref_list={"match":{"ref":"E1"},"value":{"role":"Witness"}}`},
		{"--link-add", `event_ref_list={"ref":"E999","role":"Witness"}`},
		{"--link-add", `person_ref_list={"ref":"I1","rel":"Neighbor","citation_list":["C999"]}`},
		{"--link-remove", `event_ref_list={"ref":"E999"}`},
	} {
		start := len(server.Requests())
		if _, _, err := execute(t, "", append(append(base, "people", "edit", "I1"), flags...)...); err == nil || len(mutations(server.Requests()[start:])) != 0 {
			t.Fatalf("unsafe/missing link target wrote: %v, %v", flags, err)
		}
	}
	start := len(server.Requests())
	if _, _, err := execute(t, "", append(base, "families", "edit", "F1", "--link-add", `child_ref_list={"ref":"I1"}`)...); err == nil || len(server.Requests()) != start {
		t.Fatalf("unchecked reciprocal child link made requests: %v", err)
	}
}
