package contract_test

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/cli"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

func (s session) confirmed(t *testing.T, input string, args ...string) resource.Object {
	t.Helper()
	preview := s.command(t, input, append(append([]string{}, args...), "--dry-run")...)
	return s.command(t, input, append(append([]string{}, args...), "--expect", preview.Str("review_hash"))...)
}

func (s session) refusedByServer(t *testing.T, input string, status int, args ...string) {
	t.Helper()
	preview := s.command(t, input, append(slices.Clone(args), "--dry-run")...)
	args = append(append(slices.Clone(s.base), args...), "--expect", preview.Str("review_hash"))
	var output, diagnostics bytes.Buffer
	err := cli.Run(t.Context(), "contract-test", args, cli.Streams{In: strings.NewReader(input), Out: &output, Err: &diagnostics}, s.env)
	var api *gramps.APIError
	if !errors.As(err, &api) || api.StatusCode != status {
		t.Fatal("refusal did not come from the native server", status, output.String(), diagnostics.String(), err)
	}
}
