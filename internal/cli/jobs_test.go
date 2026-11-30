package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestInvalidWaitLimitsDoNotContactServerOrCreateBackups(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	srv := grampsfake.New(t)
	dir := filepath.Join(t.TempDir(), "backups")
	base := []string{"--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json")}
	for _, limit := range []string{"0s", "-1s"} {
		for _, args := range [][]string{{"server-job", "wait", "t1"}, {"backup", dir}} {
			_, _, err := execute(t, "", append(append(append([]string{}, base...), args...), "--max-wait", limit)...)
			if err == nil || ExitCode(err) != ExitUsage || !strings.HasSuffix(err.Error(), `for "--max-wait" flag: must be positive`) {
				t.Fatalf("invalid wait accepted or validated too late: %v %s: %v", args, limit, err)
			}
		}
	}
	if len(srv.Requests()) != 0 {
		t.Fatalf("invalid wait made %d requests", len(srv.Requests()))
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("invalid wait created a backup directory: %v", err)
	}
}
