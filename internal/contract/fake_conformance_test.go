package contract_test

import (
	"testing"

	"github.com/Loufe/grmps/internal/testutil/grampsconformance"
)

func TestNativeFakeConformance(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	grampsconformance.Run(t, s.writer, s.tokens.Access)
}
