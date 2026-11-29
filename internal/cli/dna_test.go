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
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestDNAParserAndGenericParserPOSTReadWhileWriteLockIsHeld(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "opaque")
	text := "\t1,100,200,12.5,300,P,évidence\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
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
	result := write.DNAResult{MutationResult: write.MutationResult{Record: resource.Object{"handle": "tested"}, Outcome: planmodel.Single(planmodel.Record{Type: "person", Handle: "tested", Outcome: "updated", Verified: true})}, NativeError: "synthetic analysis failure"}
	value, err := dnaWriteValue(result)
	report, _ := resource.ObjectOf(value.Value)
	if err != nil || report.Str("native_error") != "synthetic analysis failure" || report.Obj("native") != nil || report.Str("handle") != "tested" || !value.Outcome.Verified {
		t.Fatal("failed analysis read was not reported beside the verified write", value)
	}
}
