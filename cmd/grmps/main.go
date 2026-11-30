package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/Loufe/grmps/internal/cli"
)

var version = "dev"

func main() {
	// Return EPIPE to the CLI so completed writes can report their recovery
	// handles on stderr even when a downstream command closes stdout.
	signal.Ignore(syscall.SIGPIPE)
	os.Exit(run())
}

func run() int {
	ctx, stop := interruptContext(context.Background(), os.Stderr, os.Exit)
	defer stop()
	info, _ := debug.ReadBuildInfo()
	if err := cli.Execute(ctx, buildVersion(version, info)); err != nil {
		return cli.ExitCode(err)
	}
	return 0
}

// interruptContext cancels on the first SIGINT or SIGTERM so the command can
// stop and report any write outcome; a second signal exits immediately.
func interruptContext(parent context.Context, diagnostic io.Writer, exit func(int)) (context.Context, func()) {
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	ctx, cancel := context.WithCancelCause(parent)
	done := make(chan struct{})
	go func() {
		select {
		case sig := <-signals:
			cancel(fmt.Errorf("%w: %s", cli.ErrInterrupted, sig))
		case <-done:
			return
		}
		select {
		case sig := <-signals:
			// A second signal must exit even when stderr is unavailable.
			_, _ = fmt.Fprintf(diagnostic, "grmps: second signal (%s); exiting without waiting for the command to stop; inspect any write before repeating it\n", sig)
			exit(cli.ExitInterrupted)
		case <-done:
		}
	}()
	return ctx, func() {
		signal.Stop(signals)
		close(done)
		cancel(nil)
	}
}

func buildVersion(stamped string, info *debug.BuildInfo) string {
	if stamped != "dev" {
		return stamped
	}
	if info != nil && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}
