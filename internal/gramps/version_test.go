package gramps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

// verified is the release the package's test clients are verified against.
const verified = "3.26"

func TestVersionsCompareLeadingMinors(t *testing.T) {
	for server, noted := range map[string]bool{
		"": false, "3.26.0": false, "v3.26.1": false, "3.26.2.dev3": false, "3.26.0.post1": false, "3.26rc1": false,
		"3.27.0rc1": true, "3.25.9.post1": true, "3.260.0": true, "unknown": true,
	} {
		if got := VersionNote(server, verified) != ""; got != noted {
			t.Errorf("VersionNote(%q) noted = %t", server, got)
		}
	}
	for server, older := range map[string]bool{"3.24.0rc1": true, "3.25.9": true, "2.30.0": true, "3.26.0rc1": false, "v3.27.0": false, "4.0.0": false, "unknown": false} {
		if order, ok := compareMinors(server, verified); (ok && order < 0) != older {
			t.Errorf("compareMinors(%q) = %d, %t", server, order, ok)
		}
	}
	for _, pinned := range []string{"", "3.26.0", "v3.26", "3"} {
		if _, _, err := New(Config{URL: "http://127.0.0.1:1", Timeout: time.Second, VerifiedVersion: pinned}); err == nil {
			t.Errorf("New accepted verified version %q", pinned)
		}
	}
}

// reportingVersion answers metadata/server/, which every refresh reads, with
// a release of verified and serves other requests with handler.
func reportingVersion(t *testing.T, handler http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/metadata/server/" {
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"gramps_webapi":{"version":%q}}`, verified+".0"))
			return
		}
		handler(w, r)
	})
}

func TestVersionCacheWaitersGiveUpWithTheirContext(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/metadata/server/" {
			if reads.Add(1) == 1 {
				close(started)
			}
			<-release
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"gramps_webapi":{"version":%q}}`, verified+".1"))
			return
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
	}))
	defer server.Close()
	finishVersionRead := sync.OnceFunc(func() { close(release) })
	defer finishVersionRead()
	versions := &VersionCache{}
	client := func() *Client {
		client, _, err := New(Config{URL: server.URL, Timeout: 10 * time.Second, VerifiedVersion: verified, Session: Session{Tokens: Tokens{Access: "token"}}, Versions: versions})
		if err != nil {
			t.Fatal(err)
		}
		return client
	}
	leader, first := client(), make(chan error, 1)
	go func() {
		_, err := leader.Get(t.Context(), "people/", nil)
		first <- err
	}()
	testcheck.Receive(t, started, "leader version request")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := client().Get(ctx, "people/", nil); !errors.Is(err, context.Canceled) {
		t.Fatal("a waiter did not give up with its context", err)
	}
	finishVersionRead()
	if err := testcheck.Receive(t, first, "leader version check"); err != nil {
		t.Fatal(err)
	}
	if _, err := client().Get(t.Context(), "people/", nil); err != nil || reads.Load() != 1 {
		t.Fatal("a later client read the version again", reads.Load(), err)
	}
}
