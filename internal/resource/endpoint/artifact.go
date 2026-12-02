package endpoint

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/resource"
)

// ArtifactOptions selects an exporter or report plugin and how long to observe
// its generation job.
type ArtifactOptions struct {
	Kind, ID string
	job.NativeOptions
}

// Validate checks the plugin and job limits without reading the server.
func (options ArtifactOptions) Validate() error {
	if err := ArtifactID(options.ID); err != nil {
		return err
	}
	if options.Kind != "reports" && options.Kind != "exporters" {
		return errors.New("unsupported artifact kind")
	}
	return job.ValidateLimits(options.MaxWait, options.PollInterval)
}

// ArtifactResult is a generation's receipt: the plugin, its job and last state, the artifact once generated and the download once saved.
type ArtifactResult struct {
	Plugin     string `json:"plugin"`
	JobID      string `json:"job_id,omitempty"`
	State      string `json:"state,omitempty"`
	Complete   bool   `json:"complete"`
	Artifact   any    `json:"artifact,omitempty"`
	Downloaded bool   `json:"downloaded"`
	*job.Download
}

// Artifact dispatches exactly once. Waiting only observes the existing job;
// its ID and last state survive every subsequent failure. deliver claims the
// destination before prepare or dispatch starts, since native processed
// downloads consume their result, and runs fill with its writer, or with nil
// when no download was requested. A writer implies waiting.
func Artifact(ctx context.Context, client *gramps.Client, options ArtifactOptions, prepare func(context.Context) (url.Values, error), deliver func(fill func(io.Writer) error) error) (*ArtifactResult, error) {
	if err := options.Validate(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, options.MaxWait)
	defer cancel()
	result := &ArtifactResult{Plugin: options.ID}
	process := func(writer io.Writer) error {
		query, err := prepare(ctx)
		if err != nil {
			return err
		}
		operation, err := job.NativeOperation(ctx, client, client.Do, options.Kind+"/"+url.PathEscape(options.ID)+"/file", query, job.NativeOptions{Wait: options.Wait || writer != nil, MaxWait: options.MaxWait, PollInterval: options.PollInterval}, false)
		if operation != nil && operation.JobID != "" {
			result.JobID, result.State = operation.JobID, string(operation.State)
		}
		if err != nil || !operation.Complete {
			return err
		}
		ready := operation.Result
		if _, err := job.ResultRequest(ready); err != nil {
			return fmt.Errorf("generation finished with an invalid artifact: %w", err)
		}
		result.Artifact, result.State, result.Complete = ready, string(job.Success), true
		if writer != nil {
			receipt, err := (job.Runtime{Client: client}).DownloadResult(ctx, ready, writer)
			if err != nil {
				return fmt.Errorf("artifact download failed; inspect the existing job/result before generating another artifact: %w", err)
			}
			result.Download, result.Downloaded = &receipt, true
		}
		return nil
	}
	err := deliver(process)
	return result, err
}

// ExportQuery checks that the exporter is installed and returns its native
// query, resolving an anchor person to its Gramps ID.
func ExportQuery(ctx context.Context, client *gramps.Client, extension string, options resource.Object, person string) (url.Values, error) {
	if _, err := ExporterProfile(ctx, client, extension); err != nil {
		return nil, err
	}
	return exportParameters(ctx, resource.NewLookup(client), options, person)
}

// ReportQuery reads the report's profile and returns its native query.
func ReportQuery(ctx context.Context, client *gramps.Client, id string, options resource.Object, locale string) (url.Values, error) {
	profile, err := ReportProfile(ctx, client, id)
	if err != nil {
		return nil, err
	}
	return reportParameters(profile, options, locale)
}
