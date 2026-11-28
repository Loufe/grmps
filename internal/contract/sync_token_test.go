package contract_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
)

func TestNativeLabelledSyncTokenLifecycle(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	before := *s.tokens
	configPath := s.command(t, "", "auth", "status").Str("config")
	configBefore, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	calendarPath := filepath.Join(t.TempDir(), "calendar.json")
	preview := s.command(t, "", "anniversaries", "token", "create", "--output", calendarPath, "--dry-run")
	s.command(t, "", "anniversaries", "token", "create", "--output", calendarPath, "--expect", preview.Str("review_hash"))

	firstID, first, firstPath := createNativeSyncToken(t, s, "laptop")
	s.refusedByServer(t, "", 409, "auth", "sync-token", "create", "--label", "laptop", "--output", filepath.Join(t.TempDir(), "duplicate.json"))
	_, second, _ := createNativeSyncToken(t, s, "desktop")
	device := s
	device.base = slices.Clone(s.base)
	for i, arg := range device.base {
		if arg == "--config" {
			device.base[i+1] = filepath.Join(t.TempDir(), "device-session.json")
		}
	}
	device.command(t, "", "auth", "import-token", "--token", "@"+firstPath)

	if err := exchangeNativeSyncToken(t, s, first); err != nil {
		t.Fatal("first device could not exchange for a native session", endpoint.CredentialRequestError(err))
	}
	if err := exchangeNativeSyncToken(t, s, second); err != nil {
		t.Fatal("second device could not exchange for a native session", endpoint.CredentialRequestError(err))
	}
	listed := s.command(t, "", "auth", "sync-token", "list")
	if listed.Str("count") != "2" || listed.Str("scope") != "sync" {
		t.Fatal("native device token list differs", listed)
	}
	preview = s.command(t, "", "auth", "sync-token", "revoke", firstID, "--dry-run")
	revoked := s.command(t, "", "auth", "sync-token", "revoke", firstID, "--expect", preview.Str("review_hash"))
	if revoked["verified"] != true {
		t.Fatal("native selected revocation not verified", revoked)
	}
	s.refusedByServer(t, "", 404, "auth", "sync-token", "revoke", firstID)
	var rejected *gramps.APIError
	if err := exchangeNativeSyncToken(t, s, first); !errors.As(err, &rejected) || rejected.StatusCode != 401 {
		t.Fatal("revoked device did not reject its persistent token with 401", endpoint.CredentialRequestError(err))
	}
	if exchangeNativeSyncToken(t, s, second) != nil {
		t.Fatal("revoking another device invalidated the surviving device")
	}
	if status := s.command(t, "", "anniversaries", "token", "status"); status["active"] != true {
		t.Fatal("sync revocation affected the calendar scope", status)
	}
	data, err := os.ReadFile(calendarPath)
	if err != nil {
		t.Fatal(err)
	}
	var calendar endpoint.CalendarCredential
	if jsoninput.DecodeStrict(data, &calendar) != nil {
		t.Fatal("invalid private calendar credential")
	}
	if err := exchangeNativeSyncToken(t, s, calendar.Token); !errors.As(err, &rejected) || rejected.StatusCode != 401 {
		t.Fatal("calendar credential was not rejected by the sync scope", endpoint.CredentialRequestError(err))
	}
	if !reflect.DeepEqual(before, *s.tokens) {
		t.Fatal("sync lifecycle changed the controlling login session")
	}
	configAfter, err := os.ReadFile(configPath)
	if err != nil || !bytes.Equal(configBefore, configAfter) {
		t.Fatal("sync lifecycle replaced the controlling saved login", err)
	}
	s.command(t, "", "auth", "status", "--check")
}

func createNativeSyncToken(t *testing.T, s session, label string) (string, string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "device.json")
	args := []string{"auth", "sync-token", "create", "--label", label, "--output", path}
	preview := s.command(t, "", append(args, "--dry-run")...)
	created := s.command(t, "", append(args, "--expect", preview.Str("review_hash"))...)
	if created["verified"] != true || created.Obj("result")["credential_saved"] != true || created.Obj("result").Str("scope") != "sync" {
		t.Fatal("sync creation not verified", created)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var tokens gramps.Tokens
	if jsoninput.DecodeStrict(data, &tokens) != nil || tokens.Sync == "" {
		t.Fatal("private sync credential not importable")
	}
	encoded, _ := resource.Encode(created)
	if strings.Contains(string(encoded), tokens.Sync) {
		t.Fatal("native receipt exposed a sync token")
	}
	return created.Obj("result").Str("id"), tokens.Sync, path
}

func exchangeNativeSyncToken(t *testing.T, s session, token string) error {
	t.Helper()
	// The native exchange endpoint permits one request per second per IP.
	time.Sleep(1100 * time.Millisecond)
	issued := gramps.Tokens{Sync: token}
	client := open(t, s.client.BaseURL(), 5*time.Second, &issued, nil).Client()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := client.Get(ctx, "people/", nil)
	if err == nil {
		permissions, parseErr := client.TokenPermissions()
		if parseErr != nil || slices.Contains(permissions, "EditOwnUser") || issued.Refresh != "" {
			t.Fatal("sync exchange exceeded its native permissions or issued a refresh token")
		}
	}
	return err
}
