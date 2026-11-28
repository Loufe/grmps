package cli

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/config"
)

func TestCustomSessionsSharePendingMaintenanceFence(t *testing.T) {
	t.Parallel()
	base, _, dispatches, _, _ := maintenanceServer(t)
	first, _, err := execute(t, "", append(base, confirmedArgs(t, base, "tree", "repair", "--wait=false")...)...)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(t.Context(), base[3])
	if err != nil {
		t.Fatal(err)
	}
	secondPath := filepath.Join(t.TempDir(), "second-session.json")
	if err := config.Save(secondPath, cfg); err != nil {
		t.Fatal(err)
	}
	secondBase := []string{"--url", base[1], "--config", secondPath}
	second, _, err := execute(t, "", append(secondBase, confirmedArgs(t, secondBase, "tree", "repair", "--wait=false")...)...)
	if err == nil {
		t.Fatal("second session bypassed the pending native mutation", second)
	}
	if *dispatches != 1 {
		t.Fatalf("wanted one dispatch, got %d", *dispatches)
	}
	_ = first
}

func TestMaintenanceCommandDeadlineCancelsVerification(t *testing.T) {
	t.Parallel()
	base, state, dispatches, _, _ := maintenanceServer(t)
	*state = "SUCCESS"
	upstream, err := url.Parse(base[1])
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	var observed, verifying atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if observed.Load() && r.URL.Path == "/api/trees/one" {
			verifying.Store(true)
			<-r.Context().Done()
			return
		}
		if r.URL.Path == "/api/tasks/job-one" {
			observed.Store(true)
		}
		proxy.ServeHTTP(w, r)
	}))
	defer server.Close()
	base[1] = server.URL
	cfg, err := config.Load(t.Context(), base[3])
	if err != nil {
		t.Fatal(err)
	}
	cfg.URL = server.URL
	if err := config.Save(base[3], cfg); err != nil {
		t.Fatal(err)
	}
	review := executeImport(t, base, "tree", "repair", "--dry-run")
	out, _, err := execute(t, "", append(base, "tree", "repair", "--max-wait=5s", "--timeout=10s", "--deadline=2s", "--expect", review.Str("review_hash"))...)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("command deadline did not cancel verification", out, err)
	}
	if !verifying.Load() {
		t.Fatal("deadline expired before verification started")
	}
	if *dispatches != 1 {
		t.Fatal("maintenance repeated dispatch", *dispatches)
	}
}
