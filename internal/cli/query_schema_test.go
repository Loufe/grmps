package cli

import (
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

func TestQuerySchemaOfflineWithoutAuthenticationOrRequests(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	base[3] = filepath.Join(t.TempDir(), "missing-session.json")
	for _, kind := range resource.Types {
		out, diagnostic, err := execute(t, "", append(base, "query-schema", kind.Name)...)
		var value resource.Object
		if err != nil || diagnostic != "" || jsoninput.Decode([]byte(out), &value) != nil || value.Str("resource") != kind.Name || value.Str("query_model_version") != schema.NativeQueryModelVersion || len(fake.Requests()) != 0 {
			t.Fatal("query discovery used auth/HTTP or lost metadata", kind.Name, out, diagnostic, err, fake.Requests())
		}
	}
	_, diagnostic, err := execute(t, "", append(base, "query-schema", "absent", "--error-format", "json")...)
	var value resource.Object
	if err == nil || jsoninput.Decode([]byte(diagnostic), &value) != nil || value.Obj("error").Str("code") != "invalid_input" || len(fake.Requests()) != 0 {
		t.Fatal("invalid discovery type used auth/HTTP or lost category", diagnostic, err)
	}
}
