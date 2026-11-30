// Package config stores the CLI's server address and login session.
package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
)

type Config struct {
	URL      string        `json:"url"`
	Username string        `json:"username,omitempty"`
	Tree     string        `json:"tree,omitempty"`
	Tokens   gramps.Tokens `json:"tokens"`
	// ServerVersion is the server's Gramps Web API version when the tokens
	// were obtained.
	ServerVersion string `json:"server_version,omitempty"`
}

// Location finds session files: in Dir, from GRAMPS_CONFIG_DIR, when set,
// otherwise in a grmps directory of OSDir, the OS configuration directory.
type Location struct {
	Dir, OSDir string
}

// DefaultPath is the shared session file.
func (l Location) DefaultPath() (string, error) {
	if l.Dir != "" {
		if !filepath.IsAbs(l.Dir) {
			return "", errors.New("GRAMPS_CONFIG_DIR must be an absolute directory path")
		}
		return filepath.Join(l.Dir, "config.json"), nil
	}
	if l.OSDir == "" {
		return "", errors.New("locate config directory: the OS configuration directory is unknown; set GRAMPS_CONFIG_DIR")
	}
	return filepath.Join(l.OSDir, "grmps", "config.json"), nil
}

// AccountPath isolates each named account's URL and tokens in its own file.
func (l Location) AccountPath(name string) (string, error) {
	if len(name) == 0 || len(name) > 64 {
		return "", errors.New("account name must contain 1 to 64 letters, numbers, hyphens, or underscores")
	}
	for _, c := range name {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return "", errors.New("account name must contain only letters, numbers, hyphens, or underscores")
		}
	}
	path, err := l.DefaultPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), "accounts", name+".json"), nil
}

func Load(ctx context.Context, path string) (Config, error) {
	var cfg Config
	data, err := fileinput.Read(ctx, path, 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("read config: %w", err)
	}
	if err := jsoninput.Decode(data, &cfg); err != nil {
		// Avoid printing JSON snippets that might contain a token.
		return cfg, fmt.Errorf("invalid config JSON in %s", path)
	}
	return cfg, nil
}

// Save atomically replaces the file with owner-only permissions, including a
// protected ACL on Windows that does not inherit shared directory access.
func Save(path string, cfg Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	if err := atomicfile.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	if err := atomicfile.Replace(path, atomicfile.Bytes(append(data, '\n'))); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	return nil
}

func Remove(path string) error {
	err := atomicfile.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
