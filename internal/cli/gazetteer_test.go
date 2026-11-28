package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestGazetteerInvalidInputDoesNotRequestTheService(t *testing.T) {
	t.Parallel()
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	}))
	defer server.Close()
	setCGNDB(t, server.URL)
	for _, args := range [][]string{
		{"search", "Example", "--limit", "-1"},
		{"search", "Example", "--limit", "0"},
		{"search", "Example", "--limit", "1001"},
		{"search", "Example", "--province", "ZZ"},
		{"search", " "},
		{"get", "../invalid"},
	} {
		out, diagnostic, err := execute(t, "", append([]string{"--error-format", "json", "maps", "gazetteer"}, args...)...)
		var report resource.Object
		if err == nil || ExitCode(err) != ExitUsage || out != "" || jsoninput.Decode([]byte(diagnostic), &report) != nil || report.Obj("error").Str("code") != "invalid_input" {
			t.Fatal("gazetteer input did not produce a usage error", args, out, diagnostic, err)
		}
	}
	if requests.Load() != 0 {
		t.Fatal("invalid gazetteer input reached the service", requests.Load())
	}
}

func TestGazetteerSearchAcceptsLimitBoundaries(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var limits []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		limits = append(limits, r.URL.Query().Get("num"))
		mu.Unlock()
		testcheck.Check(t).Result(fmt.Fprint(w, `{"items":[]}`))
	}))
	defer server.Close()
	setCGNDB(t, server.URL)
	for _, limit := range []int{1, 1000} {
		out, _, err := execute(t, "", "maps", "gazetteer", "search", "Example", "--limit", strconv.Itoa(limit))
		var result resource.Object
		if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result["complete"] != true {
			t.Fatal("valid gazetteer limit failed", limit, out, err)
		}
	}
	mu.Lock()
	got := slices.Clone(limits)
	mu.Unlock()
	if !slices.Equal(got, []string{"1", "1000"}) {
		t.Fatal("gazetteer limit was not forwarded", got)
	}
}

func TestGazetteerServiceFailuresKeepTheirErrorClassification(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	setCGNDB(t, server.URL)
	for _, code := range []string{"command", "network"} {
		if code == "network" {
			server.Close()
		}
		for _, args := range [][]string{{"search", "Example"}, {"get", "ABCDE"}} {
			out, diagnostic, err := execute(t, "", append([]string{"--error-format", "json", "maps", "gazetteer"}, args...)...)
			var report resource.Object
			if err == nil || ExitCode(err) != ExitFailure || out != "" || jsoninput.Decode([]byte(diagnostic), &report) != nil || report.Obj("error").Str("code") != code {
				t.Fatal("gazetteer service failure lost its classification", code, args, out, diagnostic, err)
			}
		}
	}
}
