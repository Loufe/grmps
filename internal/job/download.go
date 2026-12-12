package job

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
)

// DownloadJobOptions selects an existing job and how long to observe it.
// Wait observes an unfinished job; otherwise one status read must find it
// complete.
type DownloadJobOptions struct {
	ID string
	NativeOptions
}

// DownloadReport records an existing job's last state and its artifact delivery.
type DownloadReport struct {
	JobID string `json:"job_id"`
	State State  `json:"state"`
	Delivery
}

// Delivery retains the completed byte transfer and records whether the
// destination was finalized successfully.
type Delivery struct {
	Downloaded bool `json:"downloaded"`
	*Download
}

// Finalize records the outcome of delivering a completed transfer.
func (d *Delivery) Finalize(err error) {
	d.Downloaded = err == nil && d.Download != nil
}

// DownloadJob copies an existing job's artifact without restarting work. deliver
// claims the destination before any request, since some artifacts can be
// fetched only once, and runs fill with its writer; a nil writer is refused.
// Once a status is known the report retains the job ID and last state.
func DownloadJob(ctx context.Context, client *gramps.Client, options DownloadJobOptions, deliver func(fill func(io.Writer) error) error) (*DownloadReport, error) {
	if err := options.Validate(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, options.MaxWait)
	defer cancel()
	runtime := Runtime{Client: client, PollInterval: options.PollInterval}
	var report *DownloadReport
	transfer := func(writer io.Writer) error {
		if writer == nil {
			return fault.InvalidInput(errors.New("output destination is required"))
		}
		var status Status
		var err error
		if options.Wait {
			status, err = runtime.Wait(ctx, options.ID, options.MaxWait)
		} else {
			status, err = runtime.Get(ctx, options.ID)
		}
		if status.Record != nil {
			report = &DownloadReport{JobID: options.ID, State: status.State()}
		}
		if err != nil {
			return err
		}
		if status.State() != Success {
			return fmt.Errorf("job %s is %s: %s; inspect server-job get or wait before downloading", options.ID, status.State(), shorten(status.Info()))
		}
		download, err := runtime.DownloadResult(ctx, status.Record["result_object"], writer)
		if err != nil {
			return fmt.Errorf("job %s result download failed; inspect the existing job before generating another result: %w", options.ID, err)
		}
		report.Download = &download
		return nil
	}
	err := deliver(transfer)
	if report != nil {
		report.Finalize(err)
	}
	return report, err
}
