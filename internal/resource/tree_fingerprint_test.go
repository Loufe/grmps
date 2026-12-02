package resource

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestTreeSnapshotPagesPreserveFullStateAndBoundary(t *testing.T) {
	for _, failure := range []string{"", "changed boundary", "repeated page", "truncated"} {
		t.Run(failure, func(t *testing.T) {
			boundaryReads, notePages := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/transactions/history/" {
					boundaryReads++
					id := 1
					if failure == "changed boundary" && boundaryReads == 2 {
						id++
					}
					testcheck.Check(t).Result(fmt.Fprintf(w, `[{"id":%d}]`, id))
					return
				}
				if r.URL.Query().Get("pagesize") != "1000" || r.URL.Query().Get("keys") != "" {
					t.Error("snapshot did not request complete records in 1000-record pages")
				}
				if r.URL.Path != "/api/notes/" {
					w.Header().Set("X-Total-Count", "0")
					testcheck.Check(t).Result(fmt.Fprint(w, `[]`))
					return
				}
				notePages++
				w.Header().Set("X-Total-Count", "1001")
				page, _ := strconv.Atoi(r.URL.Query().Get("page"))
				if failure == "repeated page" {
					page = 1
				}
				rows := []Object{}
				if failure != "truncated" || page == 1 {
					for i := (page - 1) * 1000; i < min(page*1000, 1001); i++ {
						// Descending handles ensure hashing still sorts across pages.
						rows = append(rows, snapshotNote(1000-i))
					}
				}
				body, _ := Encode(rows)
				testcheck.Check(t).Result(w.Write(body))
			}))
			defer server.Close()
			client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "test-token"}}})
			fingerprint, records, err := SnapshotTree(t.Context(), client)
			if failure != "" {
				if err == nil || records != nil || fingerprint.SHA256 != "" {
					t.Fatal("invalid snapshot was accepted", fingerprint, err)
				}
				return
			}
			digest := sha256.New()
			for i := range 1001 {
				body, _ := Encode(Object{"type": "notes", "record": map[string]any(snapshotNote(i))})
				digest.Write(body)
				digest.Write([]byte{'\n'})
			}
			if fingerprint.SHA256 != fmt.Sprintf("%x", digest.Sum(nil)) || fingerprint.Counts["notes"] != 1001 || fingerprint.Transaction != "1" || len(records) != 1001 || notePages != 2 || boundaryReads != 2 {
				t.Fatal("snapshot lost full fields, ordering, pagination or boundaries", fingerprint, notePages, boundaryReads, err)
			}
		})
	}
}

func snapshotNote(i int) Object {
	var record Object
	_ = jsoninput.Decode([]byte(fmt.Sprintf(`{"handle":"n%04d","gramps_id":"N%d","text":{"string":"%s"},"future":9007199254740993}`, i, i, strings.Repeat("x", 128))), &record)
	return record
}
