package media

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/stagedfile"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
)

func TestUploadAuthReplayUsesSnapshotAfterSourceChanges(t *testing.T) {
	fake := grampsfake.New(t)
	path := writetest.OriginalFile(t, "checked original")
	snapshot, err := stagedfile.SnapshotFile(context.Background(), path, fileinput.FileDigest{}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(snapshot.Close()) }()
	uploads := 0
	fake.AcceptTokens("refresh")
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.URL.Path == "/api/token/refresh/" {
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"access_token":%q}`, grampsfake.Token))
			return
		}
		if r.Method == "POST" && r.URL.Path == "/api/media/" {
			uploads++
			data, err := io.ReadAll(r.Body)
			if err != nil || string(data) != "checked original" || r.ContentLength != 16 {
				t.Error("unchecked upload", string(data), err, r.ContentLength)
			}
			if uploads == 1 {
				if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
					t.Error(err)
				}
				w.WriteHeader(401)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(data))
		}
		next(w, r)
	})
	client, writer, _ := gramps.New(gramps.Config{URL: fake.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: grampsfake.Token, Refresh: "refresh"}}})
	session := testSession(t, writer)
	change, err := session.Declare(1)
	if err != nil {
		t.Fatal(err)
	}
	record, err := UploadStaged(context.Background(), session, change, snapshot, "application/octet-stream")
	if err != nil || uploads != 2 || record.Str("handle") == "" || len(fake.Records(resource.Media)) != 1 {
		t.Fatal("upload replay failed", record, err, uploads)
	}
	if _, err := resource.VerifyMediaDigest(context.Background(), client, record.Str("handle"), snapshot.Original().FileDigest); err != nil {
		t.Fatal(err)
	}
}
