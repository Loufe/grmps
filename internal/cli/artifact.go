package cli

import (
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/spf13/cobra"
)

type artifactOptions struct {
	endpoint.ArtifactOptions
	output string
}

func artifactFlags(cmd *cobra.Command, options *artifactOptions) {
	outputFlag(cmd, &options.output, "Download to a new private file, or - for raw stdout; implies waiting")
	jobFlags(cmd, &options.NativeOptions, jobFlagHelp{wait: "Observe the dispatched job until it finishes", maxWait: "Maximum time for discovery, dispatch, waiting and downloading", pollInterval: jobPollHelp})
}
