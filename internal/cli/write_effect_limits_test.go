package cli

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestOrdinaryEventLimitIncludesNativePersonEffects(t *testing.T) {
	for _, limit := range []int{1, 2, 3} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			fake, base := recordServer(t)
			token := "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"fake-tree","permissions":["ViewPrivate","EditObject"]}`)) + ".signature"
			fake.AcceptTokens(token)
			setEnv(t, "GRAMPS_TOKEN", token)
			fake.SeedJSON(t, "events", `{"handle":"event","gramps_id":"E1","type":"Birth"}`)
			fake.SeedJSON(t, "people", `{"handle":"person1","gramps_id":"I1","birth_ref_index":0,"death_ref_index":-1,"event_ref_list":[{"ref":"event","role":"Primary"}]}`)
			fake.SeedJSON(t, "people", `{"handle":"person2","gramps_id":"I2","birth_ref_index":0,"death_ref_index":-1,"event_ref_list":[{"ref":"event","role":"Primary"}]}`)
			fake.Override("PUT /api/events/{handle}", func(w http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
				before := fake.Record(resource.Events, "event")
				var after resource.Object
				if err := json.NewDecoder(r.Body).Decode(&after); err != nil {
					t.Error(err)
					return
				}
				fake.Seed(t, "events", after)
				rows := []resource.Object{grampsfake.Transaction(resource.Events, before, after)}
				// gramps-web-api 3.26.0 api/resources/util.py:1871-1906 commits
				// these person-index effects when Birth becomes Residence.
				for _, handle := range []string{"person1", "person2"} {
					old := fake.Record(resource.People, handle)
					updated, err := resource.Clone(old)
					if err != nil {
						t.Error(err)
						return
					}
					updated["birth_ref_index"] = json.Number("-1")
					fake.Seed(t, "people", updated)
					rows = append(rows, grampsfake.Transaction(resource.People, old, updated))
				}
				if err := json.NewEncoder(w).Encode(rows); err != nil {
					t.Error(err)
				}
			})
			args := append(slices.Clone(base), "events", "edit", "E1", "--type", "Residence", "--max-record-changes", strconv.Itoa(limit))
			out, diagnostic, err := execute(t, "", args...)
			writes := mutations(fake.Requests())
			if limit < 3 && (err == nil || len(writes) != 0) {
				t.Fatalf("public CLI escaped cap: mutations=%d error=%v output=%s diagnostic=%s", len(writes), err, out, diagnostic)
			}
			if limit == 3 && (err != nil || len(writes) != 1 || fake.Record(resource.People, "person1").Str("birth_ref_index") != "-1") {
				t.Fatalf("public CLI did not execute permitted effect scope: mutations=%d error=%v output=%s", len(writes), err, out)
			}
		})
	}
}

func TestCompletedUploadResumeUsesOnlyPendingChanges(t *testing.T) {
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"person","gramps_id":"I1","media_list":[]}`)
	file := mediaLimitFile(t)
	args := append(slices.Clone(base), "media", "upload", file, "--title", "Synthetic scan", "--to", "person:I1")
	if out, _, err := execute(t, "", args...); err != nil {
		t.Fatal(out, err)
	}
	start := len(fake.Requests())
	media := fake.Records(resource.Media)[0]
	out, diagnostic, err := execute(t, "", append(args, "--resume", media.Str("gramps_id"), "--max-record-changes", "1")...)
	if err != nil || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatalf("completed no-op resume failed: error=%v output=%s diagnostic=%s", err, out, diagnostic)
	}
}

func TestMediaUploadCountsMatchSavedPlanBeforeAnyWrite(t *testing.T) {
	fake, base := recordServer(t)
	file := mediaLimitFile(t)
	out, diagnostic, err := execute(t, "", append(base, "media", "upload", file, "--title", "Synthetic scan", "--max-record-changes", "1")...)
	writes := mutations(fake.Requests())
	saved, prepErr := reconcile.Prepare(t.Context(), fake.Client(), []planmodel.Operation{{Type: "media", Input: resource.Object{"desc": "Synthetic scan"}, Upload: &planmodel.UploadInput{File: file}}})
	if prepErr != nil || saved.Work().RecordChanges != 2 {
		t.Fatal("saved upload must count original and metadata", saved.Work(), prepErr)
	}
	if err == nil || len(writes) != 0 {
		t.Fatalf("upload count differs by workflow: ordinary requests=%v saved work=%+v error=%v output=%s diagnostic=%s", requestCalls(writes), saved.Work(), err, out, diagnostic)
	}
	if out, _, err := execute(t, "", append(base, "media", "upload", file, "--title", "Synthetic scan", "--max-record-changes", "2")...); err != nil || len(mutations(fake.Requests())) != 2 {
		t.Fatal("an upload fitting the saved count was refused or used extra writes", out, err, requestCalls(fake.Requests()))
	}
}

func TestMediaUploadCountsResolvedOwnersAndPendingResumeChanges(t *testing.T) {
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"person","gramps_id":"I1","media_list":[]}`)
	fake.SeedJSON(t, "people", `{"handle":"other","gramps_id":"I2","media_list":[]}`)
	file := mediaLimitFile(t)
	args := append(slices.Clone(base), "media", "upload", file, "--title", "Synthetic scan", "--max-record-changes", "3", "--to", "person:I1", "--to", "person:id:I1", "--to", "person:handle:person")
	if out, _, err := execute(t, "", args...); err != nil || len(mutations(fake.Requests())) != 3 {
		t.Fatal("aliases of one owner changed the upload budget", out, err, requestCalls(fake.Requests()))
	}
	media := fake.Records(resource.Media)[0]
	start := len(fake.Requests())
	resume := append(slices.Clone(base), "media", "upload", file, "--title", "Synthetic scan", "--resume", media.Str("gramps_id"), "--to", "person:I2", "--max-record-changes", "1")
	out, _, err := execute(t, "", resume...)
	if err != nil || len(mutations(fake.Requests()[start:])) != 1 || len(fake.Records(resource.Media)) != 1 {
		t.Fatal("resume counted completed creation/metadata or lost its pending owner", out, err, requestCalls(fake.Requests()[start:]))
	}
	if refs := resource.List(fake.Record(resource.People, "other")["media_list"]); len(refs) != 1 || refs[0].Str("ref") != media.Str("handle") {
		t.Fatal("resume did not attach the original media", refs)
	}
}

func TestMediaUploadChecksPersonWriteBeforeUploadingOriginal(t *testing.T) {
	fake, base := recordServer(t)
	fake.SeedJSON(t, "events", `{"handle":"birth","gramps_id":"E1","type":"Birth"}`)
	fake.SeedJSON(t, "people", `{"handle":"person","gramps_id":"I1","birth_ref_index":-1,"death_ref_index":-1,"event_ref_list":[{"ref":"birth","role":"Primary"}],"media_list":[]}`)
	file := mediaLimitFile(t)
	_, _, err := execute(t, "", append(base, "media", "upload", file, "--to", "person:I1", "--max-record-changes", "3")...)
	if err == nil || !strings.Contains(err.Error(), "recalculate") || len(mutations(fake.Requests())) != 0 {
		t.Fatal("a blocked person update left a newly uploaded original", err, requestCalls(fake.Requests()))
	}
}

func TestOrdinaryEventLimitRequiresCompleteVisibility(t *testing.T) {
	fake, base := recordServer(t)
	token := "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"fake-tree","permissions":["EditObject"]}`)) + ".signature"
	fake.AcceptTokens(token)
	setEnv(t, "GRAMPS_TOKEN", token)
	fake.SeedJSON(t, "events", `{"handle":"event","gramps_id":"E1","type":"Birth"}`)
	_, _, err := execute(t, "", append(base, "events", "edit", "E1", "--type", "Residence", "--max-record-changes", "3")...)
	if err == nil || !strings.Contains(err.Error(), "ViewPrivate") || len(mutations(fake.Requests())) != 0 {
		t.Fatal("bounded event edit trusted filtered backlink visibility", err, requestCalls(fake.Requests()))
	}
}

func mediaLimitFile(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "scan.jpg")
	if err := os.WriteFile(file, []byte{0xff, 0xd8, 0xff, 0xe0, 0, 1, 2, 3}, 0600); err != nil {
		t.Fatal(err)
	}
	return file
}
