package contract_test

import (
	"os"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/testutil/clibinary"
)

func TestMain(m *testing.M) { clibinary.Main(m, "../..") }

// requireContract skips t unless GRMPS_CONTRACT and every extra opt-in are 1
// and a Docker daemon is running. Each contract starts its own disposable
// container, so it runs in parallel; performance contracts run alone so their
// timings measure one server.
func requireContract(t *testing.T, optIns ...string) {
	t.Helper()
	for _, key := range append([]string{"GRMPS_CONTRACT"}, optIns...) {
		if os.Getenv(key) != "1" {
			t.Skipf("set %s=1 (make test-contract)", key)
		}
	}
	skip, err := dockerReady()
	if err != nil {
		t.Fatal(err)
	}
	if skip != "" {
		t.Skip(skip)
	}
	if !slices.Contains(optIns, "GRMPS_PERFORMANCE") {
		t.Parallel()
	}
}
