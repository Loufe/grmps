package contract_test

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

// An empty archive changes nothing, but the native job reports the private
// originals it could restore even when its caller cannot see them. If upstream
// enforces ViewPrivate or scopes effects to visible media, remove the matching
// archive-review guard and its server-gap entry.
func checkNativeArchiveVisibilityGap(t *testing.T, server *contractServer) {
	t.Helper()
	const script = `import sys
from flask_jwt_extended import create_access_token, decode_token
from gramps_webapi.app import create_app
app = create_app()
with app.app_context():
    claims = decode_token(sys.stdin.read().strip())
    claims["permissions"].remove("ViewPrivate")
    print(create_access_token(identity=claims["sub"], additional_claims={"permissions": claims["permissions"], "tree": claims["tree"]}, fresh=True))
`
	token := docker(t, server.tokens.Access, 30*time.Second, "exec", "--interactive", server.container, "python3", "-c", script)
	client, writer, err := gramps.New(gramps.Config{URL: server.client.BaseURL(), Timeout: 30 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: strings.TrimSpace(string(token))}}})
	if err != nil {
		t.Fatal(err)
	}
	listed, err := client.Get(t.Context(), "media/", nil)
	var media []resource.Object
	if err != nil || jsoninput.Decode(listed.Body, &media) != nil || len(media) != 0 {
		t.Fatal("restricted media catalog exposed private originals", err)
	}
	var archive bytes.Buffer
	if err := zip.NewWriter(&archive).Close(); err != nil {
		t.Fatal(err)
	}
	request := gramps.Request{Method: "POST", Path: "media/archive/upload/zip", Body: archive.Bytes(), ContentType: "application/zip"}
	response, err := writer.Do(t.Context(), request)
	if err != nil {
		t.Fatal("native archive visibility gap changed; review the client guard", err)
	}
	parsed, err := job.ParseNativeResponse(request, response.Body)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err = (job.Runtime{Client: client, PollInterval: 100 * time.Millisecond}).Await(t.Context(), parsed, 30*time.Second)
	result := resource.Object{"result": parsed.Result}.Obj("result")
	missing, countErr := resource.JSONInt(result["missing"])
	// The job counts every media record missing its original, private ones
	// included (api/media_importer.py:334-350).
	if err != nil || countErr != nil || missing <= 0 || result.Str("uploaded") != "0" {
		t.Fatal("native archive visibility gap changed; review the client guard", result, err, countErr)
	}
}
