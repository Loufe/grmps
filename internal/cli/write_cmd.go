package cli

import (
	"context"
	"io"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/native"
	"github.com/spf13/cobra"
)

// writeFunc runs one write with the shared write runtime.
type writeFunc[T any] func(context.Context, write.Runtime) (T, error)

// runWrite opens the write runtime after the command's local checks, runs the
// write and outputs its result.
func (a *app) runWrite(cmd *cobra.Command, run writeFunc[write.Result]) error {
	return writeThen(a, cmd, run, func(result write.Result) error { return a.outputWrite(cmd, result) })
}

// runMutation runs a single-record mutation and outputs its changed fields,
// or the stored record with --result record.
func (a *app) runMutation(cmd *cobra.Command, run writeFunc[write.MutationResult]) error {
	return a.runMutationAs(cmd, run, changedSummary)
}

// runMutationAs runs a single-record mutation and outputs summary, or the
// stored record with --result record.
func (a *app) runMutationAs(cmd *cobra.Command, run writeFunc[write.MutationResult], summary func(write.MutationResult) output.Text) error {
	return writeThen(a, cmd, run, func(result write.MutationResult) error {
		return a.outputWrite(cmd, mutationValue(result, summary))
	})
}

// writeThen opens the write runtime, runs the write and passes a successful
// result to output.
func writeThen[T any](a *app, cmd *cobra.Command, run writeFunc[T], output func(T) error) error {
	runtime, err := a.writeRuntime(cmd)
	if err != nil {
		return err
	}
	result, err := run(cmd.Context(), runtime)
	if err != nil {
		return err
	}
	return output(result)
}

// nativeWriteFlags declares the review, receipt and job flags of a reviewed
// write that the server runs as a job.
func nativeWriteFlags(cmd *cobra.Command, options *native.ImportOptions, preview string) {
	attachReviewFlags(cmd, expectRequired, &options.DryRun, &options.Expect, preview)
	savedFileFlag(cmd, &options.Receipt, "receipt", "Required new private durable receipt file for execution")
	jobFlags(cmd, &options.Job, phasedJobHelp(true))
}

// readFunc runs one read with the authenticated client.
type readFunc func(context.Context, *gramps.Client) (output.Text, error)

// runRead opens the authenticated client after the command's local checks,
// runs the read and outputs its value.
func (a *app) runRead(cmd *cobra.Command, run readFunc) error {
	client, err := a.client(cmd.Context(), true)
	if err != nil {
		return err
	}
	value, err := run(cmd.Context(), client)
	if err != nil {
		return err
	}
	return a.outputValue(cmd, value)
}

// runPartial opens the authenticated client with timeout, unless --timeout is
// set, after the command's local checks. It runs the read and outputs any
// value the read retained, even when it failed, without hiding its error.
func (a *app) runPartial(cmd *cobra.Command, timeout time.Duration, run readFunc) error {
	client, err := a.commandClient(cmd, timeout)
	if err != nil {
		return err
	}
	value, err := run(cmd.Context(), client)
	return a.outputPartial(cmd, value, err)
}

// deliverFunc claims a read's output and runs fill with its writer: nil
// without an output, raw stdout for - or a new private file.
type deliverFunc func(fill func(io.Writer) error) error

// runDelivery checks the raw stdout rules and opens the authenticated client
// with timeout, unless --timeout is set, after the command's local checks. It
// runs a read that delivers bytes through claim. The retained result names the
// output once it is saved, and is printed even when the read failed, unless
// stdout carries the bytes.
func runDelivery[T output.Text](a *app, cmd *cobra.Command, destination string, timeout time.Duration, run func(context.Context, *gramps.Client, deliverFunc) (T, error)) error {
	if err := a.checkRawStdout(destination); err != nil {
		return err
	}
	client, err := a.commandClient(cmd, timeout)
	if err != nil {
		return err
	}
	saved := false
	result, err := run(cmd.Context(), client, func(fill func(io.Writer) error) error {
		err := deliver(destination, cmd.OutOrStdout(), fill)
		saved = err == nil && destination != ""
		return err
	})
	if destination == "-" {
		return err
	}
	var document output.Text = result
	if saved && retains(result) {
		document = delivered[T]{Document: result, Output: destination}
	}
	return a.outputPartial(cmd, document, err)
}

// delivered is a delivery's document followed by the output its bytes were saved to.
type delivered[T output.Text] struct {
	Document T      `json:",embed"`
	Output   string `json:"output"`
}

func (d delivered[T]) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(d.Document)
	p.Fields(output.Field("Output", d.Output))
	return p.Err()
}
