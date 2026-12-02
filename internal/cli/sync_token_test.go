package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestSyncTokenCommandsNeverExposeNativeSecrets(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	const secret = "synthetic-native-sync-secret"
	writes := 0
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/users/-/":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Synthetic","tree":"one"}`))
		case "/api/" + endpoint.SyncTokenPath:
			if r.Method == "POST" {
				writes++
				w.WriteHeader(409)
				testcheck.Check(t).Result(fmt.Fprintf(w, `{"message":%q}`, secret))
				return
			}
			testcheck.Check(t).Result(fmt.Fprintf(w, `[{"id":1,"label":"laptop","created_at":"2026-01-01T00:00:00","last_used_at":null,"token":%q}]`, secret))
		default:
			t.Error("unexpected scope", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	base := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "--verbose", "--result", "record", "--error-format", "json"}
	out, diag, err := execute(t, "", append(base, "auth", "sync-token", "list", "--jq", ".")...)
	if err != nil || strings.Contains(out+diag, secret) || !strings.Contains(out, "laptop") {
		t.Fatal("list exposed native secret fields", out, diag, err)
	}
	output := filepath.Join(t.TempDir(), "device.json")
	args := append(append([]string{}, base...), "auth", "sync-token", "create", "--label", "desktop", "--output", output)
	out, diag, err = execute(t, "", append(args, "--dry-run")...)
	var preview resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &preview) != nil || strings.Contains(out+diag, secret) {
		t.Fatal("preview failed or exposed credentials", out, diag, err)
	}
	out, diag, err = execute(t, "", append(args, "--expect", preview.Str("review_hash"))...)
	if err == nil || writes != 1 || strings.Contains(out+diag+err.Error(), secret) {
		t.Fatal("rejected creation exposed a native secret", out, diag, err)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatal("rejected creation kept a partial credential", err)
	}
}

func TestSyncTokenInputValidationNeedsNoSession(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	for _, args := range [][]string{{"create", "--label", "device", "--output", "-", "--dry-run"}, {"revoke", "bad", "--dry-run"}, {"revoke", "1"}} {
		_, _, err := execute(t, "", append([]string{"auth", "sync-token"}, args...)...)
		if err == nil || strings.Contains(err.Error(), "server URL") || strings.Contains(err.Error(), "login session") {
			t.Fatal("local token options were not validated first", args, err)
		}
	}
}
