package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/spf13/cobra"
)

// saveReceipt names the file --save published and its size and SHA-256 digest.
type saveReceipt struct {
	Saved  string `json:"saved"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type savedOutput struct {
	file    *atomicfile.Pending
	out     io.Writer
	digest  hash.Hash
	size    int64
	outcome *planmodel.Outcome
}

func (s *savedOutput) Write(data []byte) (int, error) {
	n, err := s.file.Write(data)
	s.digest.Write(data[:n])
	s.size += int64(n)
	return n, err
}

func (s *savedOutput) replay() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	file, err := fileinput.Open(ctx, s.file.Name())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(s.out, fileinput.ContextReader(ctx, file))
	return errors.Join(copyErr, file.Close())
}

// startSave checks the --save destination before any request or write, then
// streams stdout into a private sibling file for complete, no-clobber publication.
func (a *app) startSave(cmd *cobra.Command) error {
	if !cmd.Flags().Changed("save") {
		return nil
	}
	if a.save == "" || a.save == "-" {
		return fault.InvalidInput(errors.New("--save needs a new file path"))
	}
	if _, err := os.Lstat(a.save); err == nil {
		return fault.InvalidInput(fmt.Errorf("--save destination %s already exists; choose a new file", a.save))
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check --save destination: %w", err)
	}
	if info, err := os.Stat(filepath.Dir(a.save)); err != nil {
		return fmt.Errorf("check --save directory: %w", err)
	} else if !info.IsDir() {
		return fault.InvalidInput(fmt.Errorf("--save directory %s is not a directory", filepath.Dir(a.save)))
	}
	file, err := atomicfile.NewPending(a.save)
	if err != nil {
		return fmt.Errorf("capture --save output: %w", err)
	}
	root := cmd.Root()
	a.saved = &savedOutput{file: file, out: root.OutOrStdout(), digest: sha256.New()}
	root.SetOut(a.saved)
	return nil
}

// finishSave publishes even partial output and reports its receipt. Empty failed
// commands save nothing. Failed publication replays output; if replay also fails,
// the private capture stays available for recovery.
func (a *app) finishSave(err error) error {
	saved := a.saved
	if saved == nil {
		return err
	}
	a.saved = nil
	keep := false
	defer func() {
		if !keep {
			_ = saved.file.Cleanup()
		}
	}()
	if err != nil && saved.size == 0 {
		if cleanupErr := saved.file.Cleanup(); cleanupErr != nil {
			return combineOutputErrors(err, &outputError{Err: fmt.Errorf("cannot clean up --save capture: %w", cleanupErr), Result: saved.outcome, saveFailure: true})
		}
		return err
	}
	if saveErr := saved.file.Commit(); saveErr != nil {
		replayErr := saved.replay()
		message := fmt.Errorf("cannot save output to %s; printed it instead: %w", a.save, saveErr)
		if replayErr != nil {
			keep = true
			message = fmt.Errorf("cannot save output to %s or print it; captured output: %s: %w", a.save, saved.file.Name(), saveErr)
		}
		return combineOutputErrors(err, &outputError{Err: errors.Join(message, replayErr), Result: saved.outcome, saveFailure: true})
	}
	receipt := saveReceipt{Saved: a.save, Bytes: saved.size, SHA256: hex.EncodeToString(saved.digest.Sum(nil))}
	// The receipt has its own format and is never filtered by the saved command's jq.
	options := output.Options{}
	if a.formatter != nil && a.formatter.UsesText() {
		options.Format = "text"
	}
	formatter, _ := output.New(options)
	if printErr := formatter.Write(context.Background(), saved.out, receipt); printErr != nil {
		return combineOutputErrors(err, &outputError{Err: fmt.Errorf("output saved to %s but its receipt could not be printed: %w", a.save, printErr), Result: saved.outcome, saveFailure: true})
	}
	return err
}

func (r saveReceipt) RenderText(p *output.Layout) {
	p.Fields(output.Field("Saved", r.Saved), output.Field("Bytes", r.Bytes), output.Field("SHA256", r.SHA256))
}
