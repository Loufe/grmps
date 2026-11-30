package contract_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeAnniversaryQueriesCalendarAndPrivateTokenLifecycle(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", strings.Repeat("Ä", 100)+", Synthetic", "--surname", "Calendar")
	s.command(t, "", "events", "create", "--type", "Birth", "--date", "1990-10-10", "--to", "person:"+person.Str("gramps_id"), "--primary", "birth")
	s.command(t, "", "events", "create", "--type", "Birth", "--date", "--10-10")
	s.command(t, "", "events", "create", "--type", "Birth", "--date", "1856-10-10 (Julian)")
	s.command(t, "", "events", "create", "--type", "Death", "--date", "1980-10-10")
	query := s.command(t, "", "anniversaries", "list", "--on", "2026-10-10", "--type", "Birth")
	items := resource.List(query["anniversaries"])
	if query.Str("count") != "2" || query["complete"] != true {
		t.Fatal("native recurring date/type filter incorrect", query)
	}
	known, unknown := 0, 0
	for _, item := range items {
		if item["years_since_known"] == true {
			if item.Str("years_since") != "36" {
				t.Fatal("year count incorrect", item)
			}
			known++
		} else {
			unknown++
		}
	}
	if known != 1 || unknown != 1 {
		t.Fatal("unknown year was invented", query)
	}
	julian := s.command(t, "", "anniversaries", "list", "--on", "2026-10-22", "--type", "Birth")
	if julian.Str("count") != "1" || resource.List(julian["anniversaries"])[0].Str("years_since") != "170" {
		t.Fatal("native Gregorian calendar matching lost", julian)
	}
	limited := s.command(t, "", "anniversaries", "list", "--month", "10", "--limit", "1", "--result", "record")
	if limited.Str("count") != "1" || limited.Str("total") != "4" || limited["complete"] != false || len(resource.List(limited["records"])) != 1 {
		t.Fatal("bounded native query overclaimed completeness", limited)
	}
	credential := filepath.Join(t.TempDir(), "calendar.json")
	preview := s.command(t, "", "anniversaries", "token", "create", "--output", credential, "--dry-run")
	created := s.command(t, "", "anniversaries", "token", "create", "--output", credential, "--expect", preview.Str("review_hash"))
	if created["verified"] != true || created.Obj("result")["credential_saved"] != true {
		t.Fatal("native private token creation failed", created)
	}
	status := s.command(t, "", "anniversaries", "token", "status")
	if status["active"] != true {
		t.Fatal("native token status incorrect", status)
	}
	calendarPath := filepath.Join(t.TempDir(), "anniversaries.ics")
	exported := s.command(t, "", "anniversaries", "export", "--token", "@"+credential, "--output", calendarPath, "--type", "Birth")
	calendar, err := os.ReadFile(calendarPath)
	if err != nil || exported.Str("bytes") != strconv.Itoa(len(calendar)) || exported.Str("tree") == "" {
		t.Fatal("native calendar export result incorrect", exported, err)
	}
	// The feed lists only living people's events, so only the 1990 birth, and starts each recurrence last year. Lines fold at 75 octets.
	text := strings.ReplaceAll(string(calendar), "\r\n ", "")
	if !utf8.Valid(calendar) || !strings.HasPrefix(text, "BEGIN:VCALENDAR\r\n") || !strings.HasSuffix(text, "END:VCALENDAR\r\n") || strings.Count(text, "BEGIN:VEVENT") != 1 || !strings.Contains(text, "RRULE:FREQ=YEARLY") || !strings.Contains(text, "@"+exported.Str("tree")+".anniversaries.gramps-web") || !strings.Contains(text, fmt.Sprintf("DTSTART;VALUE=DATE:%d1010", time.Now().Year()-1)) || !strings.Contains(text, strings.Repeat("Ä", 100)) {
		t.Fatal("native calendar was filtered or altered", text)
	}
	s.confirmed(t, "", "anniversaries", "token", "revoke")
	repeat := s.confirmed(t, "", "anniversaries", "token", "revoke")
	if repeat.Str("outcome") != "unchanged" {
		t.Fatal("native inactive token revocation was not a no-op", repeat)
	}
}
