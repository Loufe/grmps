package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/spf13/cobra"
)

// objectFlag reads a JSON object given inline, as @FILE or as @-. It returns
// nil when the flag was not supplied.
func objectFlag(cmd *cobra.Command, flag, value string) (resource.Object, error) {
	if !cmd.Flags().Changed(flag) {
		return nil, nil
	}
	body, err := readInput(cmd, value)
	if err != nil {
		return nil, err
	}
	object, err := resource.DecodeMutationInput(body)
	if err != nil {
		return nil, fault.InvalidInput(fmt.Errorf("--%s needs one JSON object", flag))
	}
	return object, nil
}

// decodeFlag strictly decodes JSON given inline, as @FILE or as @- for flag.
// Malformed JSON is invalid input; read failures keep their own category.
func decodeFlag[T any](cmd *cobra.Command, flag, value string) (T, error) {
	var result T
	body, err := readInput(cmd, value)
	if err != nil {
		return result, err
	}
	if err := jsoninput.DecodeStrict(body, &result); err != nil {
		return result, fault.InvalidInput(fmt.Errorf("--%s: %w", flag, err))
	}
	return result, nil
}

// readInput returns value itself, the contents of @FILE, or stdin for @-, each
// up to fileinput.MaxBufferedInputBytes. A remote run reads @FILE only inside
// its folder.
func readInput(cmd *cobra.Command, value string) ([]byte, error) {
	path, ok := strings.CutPrefix(value, "@")
	if !ok {
		return []byte(value), nil
	}
	var data []byte
	var err error
	if path == "-" {
		data, err = readStream(cmd.Context(), cmd.InOrStdin(), fileinput.MaxBufferedInputBytes)
	} else if path, err = localFile(cmd.Context(), path); err == nil {
		data, err = fileinput.Read(cmd.Context(), path, fileinput.MaxBufferedInputBytes)
	}
	if err != nil {
		return nil, fmt.Errorf("read input from %s: %w", value, err)
	}
	return data, nil
}

// readStream reads a stream completely up to maxBytes, closing it when
// cancellation interrupts the read.
func readStream(ctx context.Context, input io.Reader, maxBytes int64) ([]byte, error) {
	return readContextInput(ctx, input, func(r io.Reader) ([]byte, error) {
		return fileinput.ReadAll(ctx, r, maxBytes)
	})
}

// readContextInput closes input only when cancellation interrupts a read.
// A custom reader without Close cannot be forcibly interrupted: the command
// returns promptly, but its read goroutine lives until that reader returns.
func readContextInput(ctx context.Context, input io.Reader, read func(io.Reader) ([]byte, error)) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ctx.Done() == nil {
		return read(input)
	}
	type result struct {
		data []byte
		err  error
	}
	ready := make(chan result)
	go func() {
		data, err := read(input)
		select {
		case ready <- result{data, err}:
		case <-ctx.Done():
		}
	}()
	interrupt := func() {
		if closer, ok := input.(io.Closer); ok {
			_ = closer.Close()
		}
	}
	select {
	case r := <-ready:
		if err := ctx.Err(); err != nil {
			interrupt()
			return nil, err
		}
		return r.data, r.err
	case <-ctx.Done():
		interrupt()
		return nil, ctx.Err()
	}
}
