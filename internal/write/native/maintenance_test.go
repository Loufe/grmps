package native

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"github.com/Loufe/grmps/internal/write"
)

func TestDispatchTreeMaintenanceFailuresRetainOnlyUncertainFences(t *testing.T) {
	for _, mode := range []string{"stale", "rejected", "refresh unavailable", "uncertain", "readback"} {
		t.Run(mode, func(t *testing.T) {
			reads, posts := 0, 0
			writer := writetest.WriterWith(t, gramps.Tokens{Access: writetest.ScopedToken("one"), Refresh: "synthetic"}, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/api/users/-/":
					testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Test","tree":"one"}`))
				case r.URL.Path == "/api/token/refresh/":
					w.WriteHeader(http.StatusServiceUnavailable)
				case r.Method == "POST":
					posts++
					switch mode {
					case "rejected":
						w.WriteHeader(403)
					case "refresh unavailable":
						w.WriteHeader(http.StatusUnauthorized)
					case "uncertain":
						w.WriteHeader(500)
					default:
						testcheck.Check(t).Result(fmt.Fprint(w, `null`))
					}
				default:
					reads++
					if mode == "readback" && reads == 3 {
						w.WriteHeader(403)
						return
					}
					name := "Original"
					if mode == "stale" && reads > 1 {
						name = "Changed"
					}
					testcheck.Check(t).Result(fmt.Fprintf(w, `{"id":"one","name":%q}`, name))
				}
			})
			client := writer.Client()
			lockPath := filepath.Join(t.TempDir(), "write.lock")
			maintenance := maintenanceWrite("-", "migrate", defaultTestJobOptions())
			plan, err := maintenance.Prepare(t.Context(), client)
			if err != nil {
				t.Fatal(err)
			}
			hash, err := plan.ReviewHash()
			if err != nil {
				t.Fatal(err)
			}
			_, err = maintenance.Run(t.Context(), write.NewRuntime(writer, lockPath), write.Review{Expect: hash, Required: true})
			if err == nil {
				t.Fatal("failure accepted", mode)
			}
			if mode == "refresh unavailable" {
				var apiErr *gramps.APIError
				if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable || write.MayHaveCommitted(err) {
					t.Fatal("refresh failure lost its cause or was classified as a possible mutation", err)
				}
			}
			_, fenceErr := ReadFence(t.Context(), lockPath)
			uncertain := mode == "uncertain" || mode == "readback"
			if (fenceErr == nil) != uncertain {
				t.Fatal("incorrect durable fence state", mode, fenceErr)
			}
			wantPosts := 1
			if mode == "stale" {
				wantPosts = 0
			}
			if posts != wantPosts {
				t.Fatal("mutation dispatched unexpectedly", mode, posts)
			}
		})
	}
}

func defaultTestJobOptions() job.NativeOptions {
	return job.NativeOptions{Wait: true, MaxWait: time.Second, PollInterval: time.Millisecond}
}
