package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"unsafe"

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

	if err := killChildrenOnExit(); err != nil {
		fmt.Fprintln(os.Stderr, "grmps.exe may outlive this launcher:", err)
	}
	command := exec.Command(filepath.Join(filepath.Dir(executable), "grmps.exe"), "mcp", "--browser-setup")
	command.Env = append(os.Environ(),
		"GRAMPS_CONFIG_DIR="+filepath.Join(appData, "grmps-codex"),
		"GRAMPS_ACCOUNT=codex",
		"GRAMPS_ACCOUNT_LOCKED=1",
		"GRAMPS_URL=",
	)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	return command.Run()
}

// killChildrenOnExit puts the launcher in a job that Windows closes, killing
// every member, when the launcher's handle to it goes: a Codex that ends the
// launcher then ends grmps.exe too instead of orphaning it. Children inherit
// the job, so grmps.exe joins it without a race at start. The handle stays open
// until the launcher exits. Without the job grmps.exe still serves Codex and
// ends when its standard input closes, so a failure only warns.
func killChildrenOnExit() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("create launcher job: %w", err)
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return fmt.Errorf("limit launcher job: %w", err)
	}
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		return fmt.Errorf("join launcher job: %w", err)
	}
	return nil
}
