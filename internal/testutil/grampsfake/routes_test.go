package grampsfake

import "testing"

func TestEveryRouteIsAPinnedAPIOperation(t *testing.T) {
	server := New(t)
	if len(server.patterns) < 10 {
		t.Fatal("fake registered too few routes", server.patterns)
	}
	for _, pattern := range server.patterns {
		if !Documented(pattern) {
			t.Errorf("fake route %q is not in the pinned OpenAPI document", pattern)
		}
	}
}

func TestDocumentedMatchesOperationsAndRejectsInventions(t *testing.T) {
	for pattern, want := range map[string]bool{
		"GET /api/people/{handle}":                        true,
		"PUT /api/people/p1":                              true,
		"GET /api/metadata/{$}":                           true,
		"POST /api/{collection}/{survivor}/merge/{other}": true,
		"GET /api/people/{handle}/invented":               false,
		"PATCH /api/people/{handle}":                      false,
		"/api/people/":                                    false,
		"GET /api/transactions/history":                   false,
	} {
		if Documented(pattern) != want {
			t.Errorf("Documented(%q) = %t", pattern, !want)
		}
	}
	defer func() {
		if recover() == nil {
			t.Fatal("override of an undocumented operation was accepted")
		}
	}()
	New(t).Override("GET /api/people/{handle}/invented", nil)
}
