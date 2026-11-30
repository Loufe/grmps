package cli

import (
	"github.com/Loufe/grmps/internal/gramps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func recordServer(t *testing.T) (*grampsfake.Server, []string) {
	t.Helper()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", grampsfake.Token)
	server := grampsfake.New(t)
	return server, []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json")}
}

func requestCalls(requests []grampsfake.Request) []string {
	calls := []string{}
	for _, request := range requests {
		calls = append(calls, request.Method+" "+request.Path)
	}
	return calls
}

// commandRequests leaves out the server-version read that a GRAMPS_TOKEN
// session sends before its first request.
func commandRequests(requests []grampsfake.Request) []grampsfake.Request {
	return slices.DeleteFunc(requests, func(request grampsfake.Request) bool { return request.Path == "/api/metadata/server/" })
}

func mutations(requests []grampsfake.Request) []grampsfake.Request {
	writes := []grampsfake.Request{}
	for _, request := range requests {
		if !gramps.ReadOperation(request.Method, request.Path) {
			writes = append(writes, request)
		}
	}
	return writes
}

// unreadableAfterLoss fails the read that resolves a lost write response, so
// the write stays uncertain. lose marks the written path; the next GET under
// it fails once.
type unreadableAfterLoss struct{ prefix atomic.Pointer[string] }

func (u *unreadableAfterLoss) lose(path string) { u.prefix.Store(&path) }

// refuse answers the resolving read and reports whether it did.
func (u *unreadableAfterLoss) refuse(w http.ResponseWriter, r *http.Request) bool {
	prefix := u.prefix.Load()
	if prefix == nil || r.Method != "GET" || !strings.HasPrefix(r.URL.Path, *prefix) || !u.prefix.CompareAndSwap(prefix, nil) {
		return false
	}
	http.Error(w, "unavailable", http.StatusServiceUnavailable)
	return true
}
