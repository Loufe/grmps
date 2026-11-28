package fileinput

import (
	"context"
	"os"

	"github.com/Loufe/grmps/internal/atomicfile"
)

func openFile(ctx context.Context, path string) (*os.File, error) { return atomicfile.Open(ctx, path) }
