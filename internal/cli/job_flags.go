package cli

import (
	"time"

	"github.com/Loufe/grmps/internal/job"
	"github.com/spf13/cobra"
)

// jobFlagHelp is one command's help for its job flags. An empty wait
// registers no --wait flag, for commands that always wait.
type jobFlagHelp struct {
	wait          string
	waitByDefault bool
	maxWait       string
	pollInterval  string
}

const (
	jobPollHelp    = "Time between job status requests (positive)"
	statusPollHelp = "Time between status requests (positive)"
)

// phasedJobHelp describes native operations whose --max-wait limits each phase.
func phasedJobHelp(wait bool) jobFlagHelp {
	return jobFlagHelp{wait: "Observe the dispatched job until it finishes", waitByDefault: wait, maxWait: "Maximum time for each operation phase; --deadline limits the whole command", pollInterval: jobPollHelp}
}

// jobFlags registers --wait, --max-wait and --poll-interval with the shared
// ten-minute and two-second defaults.
func jobFlags(cmd *cobra.Command, options *job.NativeOptions, help jobFlagHelp) {
	if help.wait != "" {
		cmd.Flags().BoolVar(&options.Wait, "wait", help.waitByDefault, help.wait)
	}
	positiveDurationFlag(cmd.Flags(), &options.MaxWait, "max-wait", 10*time.Minute, help.maxWait)
	positiveDurationFlag(cmd.Flags(), &options.PollInterval, "poll-interval", 2*time.Second, help.pollInterval)
}
