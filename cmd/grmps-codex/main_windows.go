package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func main() {
	setup := len(os.Args) == 1
	err := run(setup)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	if setup {
		fmt.Fprint(os.Stderr, "\nPress Enter to close this window.")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		os.Exit(1)
	}
}

func run(setup bool) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find bundled grmps executable: %w", err)
	}
	appData, err := windows.KnownFolderPath(windows.FOLDERID_RoamingAppData, 0)
	if err != nil {
		return fmt.Errorf("find Windows AppData: %w", err)
	}

	args := []string{"mcp"}
	if setup {
		fmt.Fprintln(os.Stderr, "Connect grmps to Gramps Web")
		fmt.Fprint(os.Stderr, "Gramps Web address: ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			return fmt.Errorf("read Gramps Web address: %w", err)
		}
		address := strings.TrimSpace(line)
		if address == "" {
			return errors.New("enter the address you use to open Gramps Web")
		}
		args = []string{"auth", "login", "--url", address}
	} else if len(os.Args) != 2 || os.Args[1] != "mcp" {
		return errors.New("expected no arguments for sign-in or mcp to start the server")
	}

	command := exec.Command(filepath.Join(filepath.Dir(executable), "grmps.exe"), args...)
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
