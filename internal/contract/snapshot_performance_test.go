package contract_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

// Opt-in measurements use a disposable native server, with disjoint page-size
// cache keys for the first (cold response cache) and second (warm) scans.
func TestNativeSnapshotPerformance(t *testing.T) {
	requireContract(t, "GRMPS_PERFORMANCE")
	s := startServer(t)
	for start := 0; start < 1101; start += 25 {
		rows := []resource.Object{}
		for i := start; i < min(start+25, 1101); i++ {
			rows = append(rows, resource.Object{"_class": "Note", "handle": fmt.Sprintf("%032x", i+1), "gramps_id": fmt.Sprintf("N%04d", i), "type": "General", "text": resource.Object{"string": strings.Repeat("transcription ", 80), "tags": []any{}}})
		}
		body, _ := resource.Encode(rows)
		if _, err := s.writer.Do(t.Context(), gramps.Request{Method: "POST", Path: "objects/", Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	target, _ := url.Parse(s.base[1])
	proxy := httputil.NewSingleHostReverseProxy(target)
	var pageSize atomic.Value
	pageSize.Store("100")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("pagesize") == "1000" {
			query := r.URL.Query()
			query.Set("pagesize", pageSize.Load().(string))
			r.URL.RawQuery = query.Encode()
		}
		proxy.ServeHTTP(w, r)
	}))
	defer server.Close()
	tokens, observe := *s.tokens, new(func(gramps.RequestMetric))
	client := open(t, server.URL, 30*time.Second, &tokens, observe).Client()
	var expected resource.TreeFingerprint
	for _, size := range []string{"100", "1000"} {
		pageSize.Store(size)
		for _, cache := range []string{"cold", "warm"} {
			requests := 0
			var bytes, largest int64
			*observe = func(metric gramps.RequestMetric) {
				requests++
				bytes += metric.Bytes
				largest = max(largest, metric.Bytes)
			}
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			started := time.Now()
			fingerprint, records, err := resource.SnapshotTree(t.Context(), client)
			runtime.ReadMemStats(&after)
			if err != nil || len(records) != 1101 {
				t.Fatal("native snapshot failed", len(records), err)
			}
			if expected.SHA256 == "" {
				expected = fingerprint
			} else if fingerprint.SHA256 != expected.SHA256 || fingerprint.Transaction != expected.Transaction {
				t.Fatal("page size or cache changed full native snapshot", fingerprint, expected)
			}
			t.Logf("pagesize=%s cache=%s requests=%d bytes=%d largest_response=%d allocated=%d elapsed=%s", size, cache, requests, bytes, largest, after.TotalAlloc-before.TotalAlloc, time.Since(started))
		}
	}
}
