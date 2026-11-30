package contract_test

import (
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestReadOnlyQueryContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	s.command(t, "", "people", "create", "--given", "Query subject")
	release, err := lock.Write(t.Context(), s.sharedWriteLockPath(), lock.Owner{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, kind := range resource.Types {
		result := s.command(t, "", "--lock-timeout", "0", "api", "POST", kind.Name+"/query/", "--data", `{"select":["handle"],"limit":1}`)
		if result["outcome"] != nil || result["items"] == nil {
			t.Fatal("native read query produced a write result", kind.Name, result)
		}
	}
}
