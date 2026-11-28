package cli

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestLogoutCannotRaceSessionRefreshPersistence(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	path := filepath.Join(t.TempDir(), "session.json")
	cfg := config.Config{URL: "http://example.invalid", Username: "Alice", Tokens: gramps.Tokens{Access: "saved", Refresh: "saved-refresh"}}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	release, err := lock.Session(t.Context(), path+".session.lock", 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { release() }()
	args := []string{"--config", path, "--lock-timeout", "0", "auth", "logout"}
	if _, _, err := execute(t, "", slices.Clone(args)...); err == nil {
		t.Fatal("logout changed a session during refresh")
	}
	if stored, err := config.Load(t.Context(), path); err != nil || stored != cfg {
		t.Fatal("blocked logout changed the session", err)
	}
	release()
	release = func() {}
	if _, _, err := execute(t, "", args...); err != nil {
		t.Fatal(err)
	}
	if stored, err := config.Load(t.Context(), path); err != nil || stored != (config.Config{}) {
		t.Fatal("logout did not remove the saved session", err)
	}
}
