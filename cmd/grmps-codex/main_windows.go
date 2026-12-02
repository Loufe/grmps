package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func main() {
	if err := run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find bundled grmps executable: %w", err)
	}
	appData, err := windows.KnownFolderPath(windows.FOLDERID_RoamingAppData, 0)
	if err != nil {
		return fmt.Errorf("find Windows AppData: %w", err)
	}

	command := exec.Command(filepath.Join(filepath.Dir(executable), "grmps.exe"), "mcp", "--browser-setup")
	command.Env = append(os.Environ(),
		"GRAMPS_CONFIG_DIR="+filepath.Join(appData, "grmps-codex"),
		"GRAMPS_ACCOUNT=codex",
		"GRAMPS_ACCOUNT_LOCKED=1",
		"GRAMPS_URL=",
		"GRAMPS_FOLDER=",
	)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	return command.Run()
}
