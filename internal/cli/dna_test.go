package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestDNAParserAndGenericParserPOSTReadWhileWriteLockIsHeld(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "opaque")
	text := "\t1,100,200,12.5,300,P,évidence\n"
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/parsers/dna-match" {
			t.Error("incorrect parser endpoint", r.Method, r.URL.Path)
		}
		var body map[string]string
		testcheck.Check(t).Error(json.NewDecoder(r.Body).Decode(&body))
		if body["string"] != text {
			t.Error("raw input changed")
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `[{"chromosome":"1","start":100,"stop":200,"side":"P","cM":12.5,"SNPs":300,"comment":"évidence","unknown":9223372036854775807}]`))
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "session.json")
	lockPath := testSharedWriteLockPath(t)
	release, err := lock.Write(t.Context(), lockPath, lock.Owner{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	base := []string{"--url", server.URL, "--config", path, "--lock-timeout", "0"}
	if _, _, err := execute(t, text, append(base, "dna", "parse", "--input", "@-", "--strict")...); err != nil {
		t.Fatal("DNA read was blocked by a writer", err)
	}
	body, _ := json.Marshal(map[string]string{"string": text})
	if _, _, err := execute(t, string(body), append(base, "api", "POST", "parsers/dna-match", "--data", "@-")...); err != nil {
		t.Fatal("generic DNA parser read was blocked", err)
	}
}

func TestDNAWritesRejectInvalidRowsBeforeAnySession(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	_, _, err := execute(t, "Name,Match,Chromosome,Start,End,cM\nSynthetic,Example,3,100,2000\n", "dna", "add-match", "I1", "I2", "--segments", "@-", "--source", "S1")
	if err == nil || !strings.Contains(err.Error(), "Gramps Web fails on shorter rows") {
		t.Fatal("a DNA row the server fails on was not refused before session setup", err)
	}
	_, _, err = execute(t, "", "dna", "parse", "--input", "Name,Match,Chromosome,Start,End,cM\nSynthetic,Example,3,100,2000")
	if err == nil || !strings.Contains(err.Error(), "Gramps Web fails on shorter rows") {
		t.Fatal("a DNA row the server fails on was sent to the parser", err)
	}
	_, _, err = execute(t, "", "dna", "set-ydna", "I1", "--snps", "M269+, L21", "--source", "S1")
	if err == nil || !strings.Contains(err.Error(), "1 Y-DNA SNP items rejected") {
		t.Fatal("rejected SNP item was not reported before session setup", err)
	}
}

func TestDNAWriteValueReportsAFailedAnalysisRead(t *testing.T) {
	t.Parallel()
	result := write.DNAResult{MutationResult: write.MutationResult{Kind: resource.People, Record: resource.Object{"handle": "tested"}, Outcome: planmodel.Single(planmodel.Record{Type: "person", Handle: "tested", Outcome: "updated", Verified: true})}, NativeError: "synthetic analysis failure"}
	value := dnaWriteValue(result)
	report, _ := resource.ObjectOf(value.Value)
	if report.Str("native_error") != "synthetic analysis failure" || report.Obj("native") != nil || report.Str("handle") != "tested" || !value.Outcome.Verified {
		t.Fatal("failed analysis read was not reported beside the verified write", value)
	}
}

func TestDNAReadTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"private-person-handle","gramps_id":"I1","primary_name":{"first_name":"Alex"},"person_ref_list":[{"rel":"DNA","ref":"private-match-handle"}]}`)
	fake.Override("GET /api/people/private-person-handle/dna/matches", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"private-match-handle","person_ref_idx":0,"relation":"Cousin","segments":[{"chromosome":"1","start":100,"stop":200,"cM":12.5,"SNPs":300,"side":"P"}]}]`))
	})
	fake.Override("GET /api/people/private-person-handle/ydna", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `{"clade_lineage":[{"name":"TEST-1"},{"name":"TEST-2"}],"tree_version":"test release"}`))
	})
	out := commandText(t, base, []string{"dna", "matches", "I1"}, "I1 Alex", "DNA matches (1)", "Cousin", "Segments for association 0 (1)", "12.5", "Paternal")
	if strings.Contains(out, "private-match-handle") {
		t.Error("DNA match exposed a handle", out)
	}
	commandText(t, base, []string{"dna", "ydna", "I1"}, "I1 Alex", "YFull tree version:", "Haplogroup lineage (2)", "TEST-2")
}

func TestDNAParseAndAssociationTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"private-person","gramps_id":"I1","primary_name":{"first_name":"Alice"},"person_ref_list":[]}`)
	fake.SeedJSON(t, "people", `{"handle":"private-match","gramps_id":"I2","primary_name":{"first_name":"Billy"}}`)
	fake.SeedJSON(t, "sources", `{"handle":"private-source","gramps_id":"S1","title":"Synthetic matches"}`)
	fake.Override("POST /api/parsers/dna-match", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `[{"chromosome":"1","start":100,"stop":200,"cM":12.5,"SNPs":300,"side":"P"}]`))
	})
	segments := "1,100,200,12.5,300,P"
	commandText(t, base, []string{"dna", "parse", "--input", segments}, "Segments parsed:", "Segments (1)", "12.5", "Paternal")
	commandText(t, base, []string{"dna", "add-match", "I1", "I2", "--segments", segments, "--source", "S1", "--dry-run"},
		"DNA association index:", "Segments parsed:", "Notes read for segments (1)", "Apply:")
}
