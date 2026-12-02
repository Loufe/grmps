package resource

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestCollectionCompletenessAndProjectionAcrossPages(t *testing.T) {
	for _, header := range []bool{false, true} {
		t.Run(strconv.FormatBool(header), func(t *testing.T) {
			var pages []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				pages = append(pages, r.URL.Query().Get("page"))
				if r.URL.Query().Get("keys") != "title,handle" {
					t.Error("projection did not request internal handles")
				}
				if header {
					w.Header().Set("X-Total-Count", "3")
				}
				switch r.URL.Query().Get("page") {
				case "1":
					testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"s1","title":"Same"},{"handle":"s2","title":"Same"}]`))
				case "2":
					testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"s3","title":"Same"}]`))
				case "3":
					testcheck.Check(t).Result(fmt.Fprint(w, `[]`))
				default:
					t.Error("unexpected page")
					w.WriteHeader(500)
				}
			}))
			defer server.Close()
			client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "test-token"}}})
			query := url.Values{"keys": {"title"}}
			result, err := ReadCollection(context.Background(), client, "sources/", query, 2)
			if err != nil || len(result.Records) != 3 || !result.Complete || result.Total == nil || *result.Total != 3 || result.NextPage != nil || query.Get("keys") != "title" || query.Has("page") {
				t.Fatalf("exhaustive read lost totals or mutated its query: %v, %v", result, err)
			}
			for _, record := range result.Records {
				if len(record) != 1 || record.Str("title") != "Same" {
					t.Fatalf("internal projection handle leaked: %v", record)
				}
			}
			want := []string{"1", "2"}
			if !header {
				want = append(want, "3")
			}
			if !reflect.DeepEqual(pages, want) {
				t.Fatalf("read ended early or fetched unnecessary pages: %v", pages)
			}
		})
	}
}

func TestCollectionRejectsChangingRepeatedAndTruncatedPages(t *testing.T) {
	for _, scenario := range []string{"changing total", "repeated handle", "truncated", "invalid total", "null", "trailing JSON", "missing handle", "HTTP failure"} {
		t.Run(scenario, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				page := r.URL.Query().Get("page")
				w.Header().Set("X-Total-Count", "2")
				if page == "1" && scenario != "invalid total" && scenario != "null" && scenario != "trailing JSON" && scenario != "missing handle" {
					testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"s1"}]`))
					return
				}
				switch scenario {
				case "changing total":
					w.Header().Set("X-Total-Count", "3")
					testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"s2"}]`))
				case "repeated handle":
					testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"s1"}]`))
				case "truncated":
					testcheck.Check(t).Result(fmt.Fprint(w, `[]`))
				case "invalid total":
					w.Header().Set("X-Total-Count", "bad")
					testcheck.Check(t).Result(fmt.Fprint(w, `[]`))
				case "null":
					testcheck.Check(t).Result(fmt.Fprint(w, `null`))
				case "trailing JSON":
					testcheck.Check(t).Result(fmt.Fprint(w, `[] []`))
				case "missing handle":
					testcheck.Check(t).Result(fmt.Fprint(w, `[{"title":"Missing"}]`))
				case "HTTP failure":
					w.WriteHeader(503)
					testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
				}
			}))
			defer server.Close()
			client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "test-token"}}})
			result, err := ReadCollection(context.Background(), client, "sources/", nil, 1)
			if err == nil || len(result.Records) != 0 {
				t.Fatalf("incomplete data was returned as a result: %v, %v", result, err)
			}
			// A total that changes or outruns the pages means the records changed.
			var domain *fault.Error
			if changed := scenario == "changing total" || scenario == "truncated"; changed != (errors.As(err, &domain) && domain.Code == fault.ConflictCode) {
				t.Fatal("changed collection misclassified", scenario, err)
			}
		})
	}
}

func TestOnePageCannotClaimCompletenessWithoutATotal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"s1"}]`))
	}))
	defer server.Close()
	client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "test-token"}}})
	result, err := ReadPages(context.Background(), client, "sources/", nil, Paging{Page: 1, Size: 20})
	if err != nil || result.Complete || result.Total != nil || result.NextPage == nil || *result.NextPage != 2 {
		t.Fatalf("unknown total was treated as complete: %v, %v", result, err)
	}
	if _, err := ReadPages(context.Background(), client, "sources/", nil, Paging{Page: 2, Size: 20, All: true}); err == nil || !strings.Contains(err.Error(), "page 1") {
		t.Fatalf("--all silently started after page 1: %v", err)
	}
}

func TestLimitedPageRetainsRequestedOffset(t *testing.T) {
	for _, header := range []bool{false, true} {
		for _, page := range []int{1, 2, 3} {
			t.Run(fmt.Sprintf("total=%t/page=%d", header, page), func(t *testing.T) {
				// Only a read from page 1 can shrink its pages to the limit
				// without moving their offset.
				size := map[bool]int{true: 3, false: 20}[page == 1]
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					q := r.URL.Query()
					if q.Get("page") != strconv.Itoa(page) || q.Get("pagesize") != strconv.Itoa(size) {
						t.Errorf("limit changed the requested page: %s", r.URL.RawQuery)
					}
					if header {
						w.Header().Set("X-Total-Count", "45")
					}
					requestedPage, _ := strconv.Atoi(q.Get("page"))
					size, _ := strconv.Atoi(q.Get("pagesize"))
					testcheck.Check(t).Result(fmt.Fprint(w, "["))
					start := (requestedPage-1)*size + 1
					for id := start; id <= min(start+size-1, 45); id++ {
						if id != start {
							testcheck.Check(t).Result(fmt.Fprint(w, ","))
						}
						testcheck.Check(t).Result(fmt.Fprintf(w, `{"handle":"s%d","gramps_id":"S%d"}`, id, id))
					}
					testcheck.Check(t).Result(fmt.Fprint(w, "]"))
				}))
				defer server.Close()
				client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "test-token"}}})
				query := url.Values{"sort": {"gramps_id"}}
				result, err := ReadPages(context.Background(), client, "sources/", query, Paging{Page: page, Size: 20, Limit: 3})
				if err != nil {
					t.Fatal(err)
				}
				// A limit ending on a page boundary continues on the next page.
				wantFirst, wantNext := fmt.Sprintf("S%d", (page-1)*20+1), page == 1
				if len(result.Records) != 3 || result.Records[0].Str("gramps_id") != wantFirst || result.Page != page || result.PageSize != size || result.Complete || (result.NextPage != nil) != wantNext {
					t.Fatalf("limited page shifted records or lost metadata: %+v; want first %s", result, wantFirst)
				}
				if header && (result.Total == nil || *result.Total != 45) || !header && result.Total != nil {
					t.Fatalf("limited page lost the reported total: %+v", result)
				}
				if len(query) != 1 {
					t.Fatal("read mutated caller query")
				}
			})
		}
	}
}

func TestCollectionLimitCannotHideInvalidTotal(t *testing.T) {
	for _, all := range []bool{false, true} {
		for _, total := range []string{"0", "1"} {
			t.Run(fmt.Sprintf("all=%t/total=%s", all, total), func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("X-Total-Count", total)
					testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"s1"},{"handle":"s2"}]`))
				}))
				defer server.Close()
				client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "test-token"}}})
				result, err := ReadPages(context.Background(), client, "sources/", nil, Paging{Page: 1, Size: 20, Limit: 1, All: all})
				if err == nil || !strings.Contains(err.Error(), "reported total") || len(result.Records) != 0 || result.Complete {
					t.Fatalf("clipping hid an inconsistent server total: %+v, %v", result, err)
				}
			})
		}
	}
}
