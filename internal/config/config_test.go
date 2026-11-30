package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
)

func TestSaveReplacesExistingFileWithPrivatePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{}`), 0644); err != nil {
		t.Fatal(err)
	}
	cfg := Config{URL: "https://example.com/api/", Username: "owner", Tokens: gramps.Tokens{Access: "access", Refresh: "refresh"}}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	got, err := Load(t.Context(), path)
	if err != nil || got != cfg {
		t.Fatalf("Load = %#v, %v", got, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("credentials mode = %o, want 600", info.Mode().Perm())
	}
	if err := Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := Remove(path); err != nil {
		t.Fatal(err)
	}
}

func TestMalformedConfigDoesNotExposeSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, body := range []string{
		`{"tokens":"private-token"`,
		`{"tokens":{"access_token":"private-token","access_token":"replacement"}}`,
		"{\"tokens\":{\"access_token\":\"private-token\xff\"}}",
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(t.Context(), path)
		if err == nil || err.Error() != "invalid config JSON in "+path {
			t.Fatalf("unexpected error %v", err)
		}
	}
}

func TestAccountPath(t *testing.T) {
	t.Parallel()
	location := Location{Dir: t.TempDir()}
	defaultPath, err := location.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "bob", "test-account_2"} {
		path, err := location.AccountPath(name)
		want := filepath.Join(filepath.Dir(defaultPath), "accounts", name+".json")
		if err != nil || path != want {
			t.Fatalf("AccountPath(%q) = %q, %v; want %q", name, path, err, want)
		}
	}
	for _, name := range []string{"", "../alice", "bob/account", "a\\b", "..", "alice.json", "a b"} {
		if _, err := location.AccountPath(name); err == nil {
			t.Errorf("accepted invalid account %q", name)
		}
	}
}

func TestConfigDirectoryOverride(t *testing.T) {
	t.Parallel()
	dir, osDir := t.TempDir(), t.TempDir()
	path, err := Location{Dir: dir, OSDir: osDir}.DefaultPath()
	if err != nil || path != filepath.Join(dir, "config.json") {
		t.Fatalf("default session = %q, %v", path, err)
	}
	account, err := Location{Dir: dir}.AccountPath("research")
	if err != nil || account != filepath.Join(dir, "accounts", "research.json") {
		t.Fatalf("named session = %q, %v", account, err)
	}
	if path, err := (Location{OSDir: osDir}).DefaultPath(); err != nil || path != filepath.Join(osDir, "grmps", "config.json") {
		t.Fatalf("OS session = %q, %v", path, err)
	}
	if _, err := (Location{Dir: "relative-directory"}).DefaultPath(); err == nil {
		t.Fatal("relative configuration directory accepted")
	}
	if _, err := (Location{}).DefaultPath(); err == nil {
		t.Fatal("unknown configuration directory accepted")
	}
}
