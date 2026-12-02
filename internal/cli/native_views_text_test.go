package cli

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestNativeCalculationAndStatisticsText(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Example"}}`)
	fake.Override("GET /api/living/p1", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `{"probably_alive":false,"explanation":"Recorded death"}`))
	})
	fake.Override("GET /api/facts/{$}", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `[{"name":"Most common surnames","values":["Example"]}]`))
	})
	commandText(t, base, []string{"people", "living", "I1"}, "I1 Example", "living:", "Recorded death")
	commandText(t, base, []string{"statistics"}, "Rank:", "Facts (1)", "Most common surnames", "Example")
}

func TestAPIAuthoredTextAndSaveReceipt(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Example register"}`)
	commandText(t, base, []string{"api", "GET", "sources/s1", "--dry-run"}, "Dry run", "GET", "/api/sources/s1", "Apply:")
	out := filepath.Join(t.TempDir(), "result.json")
	commandText(t, base, []string{"api", "GET", "sources/s1", "--output", out}, "Output:", out, "Bytes:")
	saved := filepath.Join(t.TempDir(), "view.txt")
	commandText(t, base, []string{"sources", "show", "S1", "--save", saved}, "Saved:", saved, "SHA256:")
}

func TestAPIWriteTextPreservesNativeResponse(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	const body = `{"value":9007199254740993,"message":"Example result"}`
	reportResponse(t, fake, "PUT /api/metadata/researcher/{$}", body)
	args := []string{"api", "PUT", "metadata/researcher/", "--data", `{"name":"Example"}`}
	commandText(t, base, args, "outcome:  updated", "verified: false", "Response:", body)
	out, _, err := execute(t, "", append(slices.Clone(base), args...)...)
	const jsonReceipt = `{"outcome":"updated","affected":[],"verified":false,"result":{"response":` + body + `}}`
	if err != nil || out != jsonReceipt+"\n" {
		t.Fatalf("JSON write receipt changed: %v\n%s", err, out)
	}
}

func TestReviewedApplyUsesOriginalCredentialFileFlag(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	token := "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"fake-tree","permissions":["ViewPrivate"]}`)) + ".signature"
	fake.AcceptTokens(token)
	setEnv(t, "GRAMPS_TOKEN", token)
	fake.Override("GET /api/config/EMAIL_HOST_PASSWORD/{$}", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `"old-password"`))
	})
	path := filepath.Join(t.TempDir(), "password input.txt")
	if err := os.WriteFile(path, []byte("synthetic-hidden-password"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := append(slices.Clone(base), "--format", "text", "server-settings", "set", "EMAIL_HOST_PASSWORD", "--value", "@"+path, "--dry-run")
	out, diag, err := execute(t, "", args...)
	if err != nil || !strings.Contains(out, "server-settings set EMAIL_HOST_PASSWORD") || !strings.Contains(out, "--value='@"+path+"'") ||
		!strings.Contains(out, "--expect=") || strings.Contains(out+diag, "synthetic-hidden-password") {
		t.Fatal(out, diag, err)
	}
}

func TestMapTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	const place = `{"handle":"p1","gramps_id":"P1","title":"Example town","lat":"49.1","long":"-84.4","profile":{"name":"Example town","lat":49.1,"long":-84.4}}`
	const media = `{"handle":"m1","gramps_id":"O1","desc":"Example map","attribute_list":[{"type":"map:bounds","value":"[[1,2],[3,4]]"}]}`
	fake.SeedJSON(t, "places", place)
	fake.SeedJSON(t, "media", media)
	for path, row := range map[string]string{"places": place, "media": media} {
		fake.Override("GET /api/"+path+"/{$}", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
			w.Header().Set("X-Total-Count", "1")
			testcheck.Check(t).Result(fmt.Fprint(w, "["+row+"]"))
		})
	}
	commandText(t, base, []string{"maps", "places", "get", "P1"}, "P1 Example town", "Latitude:", "49.1", "-84.4")
	commandText(t, base, []string{"maps", "places", "list", "--geojson"}, "Mapped:", "Places (1)", "Example town", "-84.4")
	commandText(t, base, []string{"maps", "media", "get", "O1"}, "O1 Example map", "Map bounds (1)")
	commandText(t, base, []string{"maps", "media", "list"}, "Media (1)", "O1", "Example map")
}

func TestNativeTransferTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "media", `{"handle":"m1","gramps_id":"O1","mime":"image/png","path":"example.png"}`)
	fake.Override("GET /api/media/m1/file", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		w.Header().Set("Content-Type", "image/png")
		testcheck.Check(t).Result(fmt.Fprint(w, "image bytes"))
	})
	fake.Override("GET /api/exporters/ged7", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `{"extension":"ged7","name":"GEDCOM 7"}`))
	})
	fake.Override("POST /api/exporters/ged7/file", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `{"task":{"id":"export-job"}}`))
	})
	path := filepath.Join(t.TempDir(), "example.png")
	commandText(t, base, []string{"media", "download", "O1", "--output", path}, "O1", "Content type:", "image/png", "Bytes:", path)
	commandText(t, base, []string{"media", "verify", "O1", path}, "Verified:", "true", "SHA256:")
	commandText(t, base, []string{"export", "options", "ged7"}, "GEDCOM 7", "Options (", "include_children")
	commandText(t, base, []string{"export", "generate", "ged7"}, "ged7", "export-job", "server-job wait")
}

func TestSynchronousArtifactTextShowsWhereToFindTheResult(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	reportResponse(t, fake, "GET /api/reports/summary", `{"id":"summary"}`)
	reportResponse(t, fake, "POST /api/reports/summary/file",
		`{"file_name":"example.pdf","url":"/api/reports/summary/file/processed/example.pdf"}`)
	commandText(t, base, []string{"report", "generate", "summary"},
		"Plugin: summary", "SUCCESS", "Artifact:", "example.pdf", "/api/reports/summary/file/processed/example.pdf")
}

func TestRecordDiffTextDescribesLinkChangesWithoutHandles(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "events", `{"handle":"event","gramps_id":"E1","type":"Birth","place":"native-first-place"}`)
	fake.SeedJSON(t, "places", `{"handle":"native-first-place","gramps_id":"P1","title":"First town"}`)
	fake.SeedJSON(t, "places", `{"handle":"native-second-place","gramps_id":"P2","title":"Second town"}`)
	args := []string{"events", "edit", "E1", "--place", "P2", "--dry-run"}
	out := commandText(t, base, args, "event E1 update", "Place: changed (linked record)")
	if strings.Contains(out, "native-first-place") || strings.Contains(out, "native-second-place") {
		t.Fatal("preview exposed place handles", out)
	}
	jsonOut := executeImport(t, base, args...)
	changes := resource.List(resource.List(jsonOut["steps"])[0]["changes"])
	if len(changes) != 1 || changes[0].Str("from") != "native-first-place" || changes[0].Str("to") != "native-second-place" {
		t.Fatal("JSON preview lost the exact reference change", jsonOut)
	}
}

func TestNativeImageAnalysisText(t *testing.T) {
	t.Parallel()
	fake, base := ocrServer(t, "eng")
	reportResponse(t, fake, "GET /api/metadata/{$}", `{"server":{"ocr":true,"ocr_languages":["eng"],"face_detection":true},"gramps_webapi":{"version":"3.23.1"}}`)
	reportResponse(t, fake, "GET /api/media/abc/face_detection", `[[10.5,20,30.5,40]]`)
	fake.Override("POST /api/media/abc/ocr", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		w.Header().Set("Content-Type", "text/plain")
		testcheck.Check(t).Result(fmt.Fprint(w, "Example register\nFirst line\n"))
	})
	commandText(t, base, []string{"media", "ocr", "languages"}, "OCR available:", "Languages (1)", "eng")
	commandText(t, base, []string{"media", "ocr", "run", "handle:abc", "--lang", "eng"}, "O1", "Language:", "Example register\nFirst line")
	commandText(t, base, []string{"media", "faces", "detect", "handle:abc"}, "O1", "Faces (1)", "[8 13 34 47]")
}

func TestAnniversariesListText(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.Override("GET /api/events/{$}", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		w.Header().Set("X-Total-Count", "1")
		testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"e1","gramps_id":"E1","type":"Birth","date":{"dateval":[9,6,1880,false]}}]`))
	})
	commandText(t, base, []string{"anniversaries", "list", "--on", "2026-06-09"}, "Anniversaries (1)", "E1", "Birth", "1880-06-09")
}

func TestAnniversaryExportTextReceipt(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	const secret = "synthetic-calendar-secret"
	const calendar = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nEND:VCALENDAR\r\n"
	reportResponse(t, fake, "GET /api/users/-/{$}", `{"name":"Alice","tree":"one"}`)
	fake.Override("GET /api/anniversaries.ics", func(w http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
		if r.URL.Query().Get("token") != secret {
			t.Error("missing synthetic feed credential")
		}
		w.Header().Set("Content-Type", "text/calendar")
		testcheck.Check(t).Result(fmt.Fprint(w, calendar))
	})
	dest := filepath.Join(t.TempDir(), "example.ics")
	args := append(slices.Clone(base), "anniversaries", "export", "--token", "@-", "--output", dest, "--format", "text")
	out, diagnostic, err := execute(t, savedCalendarCredential(t, fake.URL, secret), args...)
	if err != nil || !strings.Contains(out, "text/calendar") || !strings.Contains(out, dest) ||
		!strings.Contains(out, "Tree:         one") || !strings.Contains(out, fmt.Sprint(len(calendar))) ||
		strings.Contains(out+diagnostic, secret) {
		t.Fatal(out, diagnostic, err)
	}
	content, err := os.ReadFile(dest)
	if err != nil || string(content) != calendar {
		t.Fatal("saved calendar changed", err, string(content))
	}
}

func TestSyncAndPermissionTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	token := "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"fake-tree","permissions":["ViewPrivate"]}`)) + ".signature"
	fake.AcceptTokens(token)
	setEnv(t, "GRAMPS_TOKEN", token)
	reportResponse(t, fake, "GET /api/users/-/{$}", `{"name":"Example","role":3,"tree":"fake-tree"}`)
	reportResponse(t, fake, "GET /api/"+endpoint.SyncTokenPath+"{$}", `[{"id":1,"label":"Laptop","created_at":"2026-01-01T00:00:00","last_used_at":null}]`)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Example register"}`)
	commandText(t, base, []string{"sync", "status"}, "fake-tree", "Example", "SHA256:", "Records (")
	commandText(t, base, []string{"sync", "changes", "--after-id", "0"}, "Baseline candidate:", "Transactions (1)", "added Source")
	commandText(t, base, []string{"permissions"}, "Example", "editor", "Operations (")
	commandText(t, base, []string{"auth", "sync-token", "list"}, "Sync devices (1)", "Laptop")
	reportResponse(t, fake, "GET /api/users/{$}", `[{"name":"Example","full_name":"Example editor","role":3,"tree":"fake-tree"}]`)
	reportResponse(t, fake, "GET /api/trees/{$}", `[{"id":"fake-tree","name":"Example tree"}]`)
	commandText(t, base, []string{"users", "list"}, "Users (1)", "Example editor", "editor", "fake-tree")
	commandText(t, base, []string{"tree", "list"}, "Trees (1)", "Example tree", "fake-tree")
}

func TestReviewedApplyCommandQuotesMultilineInput(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	commandText(t, base, []string{"notes", "create", "--text", "First line\nSecond line's text", "--dry-run"},
		"grmps notes create", `--text=$'First line\nSecond line\'s text'`)
}
