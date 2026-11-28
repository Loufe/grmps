package endpoint

import (
	"fmt"
	"strconv"

	"github.com/Loufe/grmps/internal/fault"
)

func ValidateTransactionID(id string) error {
	if _, err := strconv.ParseUint(id, 10, 64); err != nil {
		return fault.InvalidInput(fmt.Errorf("transaction ID must be a nonnegative integer"))
	}
	return nil
}
