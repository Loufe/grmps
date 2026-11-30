package cli

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/connect"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

// testEnvironment is one test's injected environment, so tests that run
// commands never read or change the process environment and can run in
// parallel.
type testEnvironment struct {
	mu        sync.Mutex
	values    map[string]string
	configDir string
	cgndb     string
	// versions makes the test one process, whose commands share the server
	// versions GRAMPS_TOKEN sessions read, as grmps mcp's tool calls do.
	versions *connect.TokenVersions
}

// environments maps test names to their environments; subtests inherit their
// parent's until they change it.
var environments sync.Map

// cleanEnvironment gives t an environment with only a private
// GRAMPS_CONFIG_DIR and OS configuration directory set.
func cleanEnvironment(t *testing.T) *testEnvironment {
	t.Helper()
	env := &testEnvironment{values: map[string]string{"GRAMPS_CONFIG_DIR": t.TempDir()}, configDir: t.TempDir(), versions: &connect.TokenVersions{}}
	environments.Store(t.Name(), env)
	t.Cleanup(func() { environments.Delete(t.Name()) })
	return env
}

// testEnv returns t's environment, inheriting the nearest parent test's, or
// a clean one when no test in the chain set one.
func testEnv(t *testing.T) *testEnvironment {
	t.Helper()
	for name := t.Name(); ; {
		if env, ok := environments.Load(name); ok {
			return env.(*testEnvironment)
		}
		index := strings.LastIndex(name, "/")
		if index < 0 {
			return cleanEnvironment(t)
		}
		name = name[:index]
	}
}

// ownEnv returns an environment t may change without affecting its parent.
func ownEnv(t *testing.T) *testEnvironment {
	t.Helper()
	env := testEnv(t)
	if current, ok := environments.Load(t.Name()); ok && current == env {
		return env
	}
	env.mu.Lock()
	copied := &testEnvironment{values: map[string]string{}, configDir: env.configDir, cgndb: env.cgndb, versions: env.versions}
	for key, value := range env.values {
		copied.values[key] = value
	}
	env.mu.Unlock()
	environments.Store(t.Name(), copied)
	t.Cleanup(func() { environments.Delete(t.Name()) })
	return copied
}

// serveServerVersion answers metadata/server/, which a sign-in and a refresh
// read, with the pinned API version, and reports whether it did.
func serveServerVersion(t *testing.T, w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/api/metadata/server/" {
		return false
	}
	testcheck.Check(t).Result(fmt.Fprintf(w, `{"gramps_webapi":{"version":%q}}`, schema.OpenAPIVersion))
	return true
}

// setEnv sets an injected environment variable for t's commands.
func setEnv(t *testing.T, key, value string) {
	t.Helper()
	env := ownEnv(t)
	env.mu.Lock()
	defer env.mu.Unlock()
	env.values[key] = value
}

// setCGNDB points t's gazetteer commands at a test service.
func setCGNDB(t *testing.T, url string) {
	t.Helper()
	env := ownEnv(t)
	env.mu.Lock()
	defer env.mu.Unlock()
	env.cgndb = url
}

func (env *testEnvironment) getenv(key string) string {
	env.mu.Lock()
	defer env.mu.Unlock()
	return env.values[key]
}

// environment is t's injected environment for Run.
func environment(t *testing.T) Environment {
	t.Helper()
	env := testEnv(t)
	env.mu.Lock()
	defer env.mu.Unlock()
	return Environment{Getenv: env.getenv, ConfigDir: env.configDir, CGNDBURL: env.cgndb, TokenVersions: env.versions}
}

// accountPath is the named account's session file in t's environment.
func accountPath(t *testing.T, name string) (string, error) {
	t.Helper()
	env := environment(t)
	return config.Location{Dir: env.Getenv("GRAMPS_CONFIG_DIR"), OSDir: env.ConfigDir}.AccountPath(name)
}

// processEnv is t's environment for a child process: the process environment
// without Gramps settings, plus t's injected values.
func processEnv(t *testing.T) []string {
	t.Helper()
	env := testEnv(t)
	result := []string{}
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "GRAMPS_") {
			result = append(result, item)
		}
	}
	env.mu.Lock()
	defer env.mu.Unlock()
	for key, value := range env.values {
		if value != "" {
			result = append(result, key+"="+value)
		}
	}
	return result
}
