package importplan

import (
	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
)

// convertDate is a collection date's native conversion, with invalid input
// classified for callers.
func convertDate(d *collection.Date) (resource.Object, string, error) {
	converted, reason, err := d.Native()
	return converted, reason, fault.InvalidInput(err)
}
