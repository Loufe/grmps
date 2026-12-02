package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestReadBooleanFlagsOverrideQuery(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	queries := make(chan url.Values, 1)
	srv := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		queries <- r.URL.Query()
		testcheck.Check(t).Result(fmt.Fprint(w, `[]`))
	}))
	defer srv.Close()
	base := []string{"--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json")}
	for _, command := range []struct {
		key  string
		args []string
	}{
		{"backlinks", []string{"people", "list"}},
	} {
		for _, scenario := range []struct {
			name, query, flag, want string
		}{
			{"explicit false", "true", "false", "false"},
			{"explicit true", "false", "true", "true"},
			{"query only", "true", "", "true"},
			{"default", "", "", ""},
		} {
			t.Run(command.key+"/"+scenario.name, func(t *testing.T) {
				args := append(append([]string{}, base...), command.args...)
				if scenario.query != "" {
					args = append(args, "-q", command.key+"="+scenario.query)
				}
				if scenario.flag != "" {
					args = append(args, "--"+command.key+"="+scenario.flag)
				}
				if _, _, err := execute(t, "", args...); err != nil {
					t.Fatal(err)
				}
				query := <-queries
				if got := query.Get(command.key); got != scenario.want || len(query[command.key]) > 1 {
					t.Fatalf("incorrect boolean precedence: %s=%v, want %q", command.key, query[command.key], scenario.want)
				}
			})
		}
	}
}
