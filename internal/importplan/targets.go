package importplan

import (
	"context"
	"fmt"
	"github.com/Loufe/grmps/internal/planmodel"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

func readImportTargets(ctx context.Context, client *gramps.Client, groups map[planmodel.Kind][]string) (map[string]resource.Object, error) {
	targets := map[string]resource.Object{}
	for _, kind := range resource.Types {
		records, err := resource.StoredBatch(ctx, client, kind, groups[planmodel.Kind(kind.Singular)], nil, nil)
		if err != nil {
			return nil, fmt.Errorf("read import %s targets: %w", kind.Singular, err)
		}
		for handle, record := range records {
			targets[kind.Singular+"/"+handle] = record
		}
	}
	return targets, nil
}
