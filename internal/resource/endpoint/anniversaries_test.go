package endpoint

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
)

func TestAnniversarySelectionUsesTimezoneAndOnYear(t *testing.T) {
	now := time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)
	selection, err := (AnniversaryOptions{Timezone: "America/Toronto"}).Selection(now, true)
	if err != nil || selection.Dates != "*/12/31" || selection.AsOf.Year() != 2025 {
		t.Fatal("today ignored explicit timezone", selection, err)
	}
	selection, err = (AnniversaryOptions{On: "2030-10-10"}).Selection(now, true)
	if err != nil || selection.Dates != "*/10/10" || selection.AsOf.Year() != 2030 {
		t.Fatal("on did not preserve year for counts", selection, err)
	}
}

func TestCredentialRequestErrorKeepsFieldDetails(t *testing.T) {
	server := &gramps.APIError{StatusCode: 422, Method: "GET", Path: "anniversaries.ics", Message: "invalid token secret-value", Fields: map[string][]string{
		"query.generation_depth": {"Must be greater than or equal to 1 and less than or equal to 9."},
		"query.token":            {"Not a valid string."},
		"json.password":          {"Shorter than minimum length 8."},
		"":                       {"free-form secret-value"},
	}}
	err := CredentialRequestError(fmt.Errorf("export: %w", server))
	var apiErr *gramps.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 422 || strings.Contains(err.Error(), "secret-value") || strings.Contains(err.Error(), "token") || strings.Contains(err.Error(), "password") {
		t.Fatalf("credential details leaked or status lost: %v", err)
	}
	if apiErr.Message != "Unprocessable Entity; query.generation_depth: Must be greater than or equal to 1 and less than or equal to 9." || len(apiErr.Fields) != 1 {
		t.Fatalf("field details lost: %q %v", apiErr.Message, apiErr.Fields)
	}
}
