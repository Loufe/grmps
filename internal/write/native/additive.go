package native

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/stagedfile"
)

// prepareNativeAdditive reviews the record counts a server importer would add
// alongside existing records. The importer assigns new handles in a non-empty
// tree, so existing handles are retained to prove afterwards that every prior
// record survived unchanged.
func prepareNativeAdditive(ctx context.Context, client *gramps.Client, input ImportInput, snapshot *stagedfile.Snapshot, interval, limit time.Duration) (ImportPlan, error) {
	plan := ImportPlan{Input: input, Original: snapshot.Original().FileDigest}
	var err error
	plan.Identity, err = nativeImportIdentity(ctx, client, input)
	if err != nil {
		return plan, err
	}
	if err := requireImporter(ctx, client, input.Extension); err != nil {
		return plan, err
	}
	var records []resource.RecordSnapshot
	plan.Baseline, records, err = resource.SnapshotTree(ctx, client)
	if err != nil {
		return plan, err
	}
	plan.BaselineHandles = map[string][]string{}
	for _, record := range records {
		plan.BaselineHandles[record.Type.Name] = append(plan.BaselineHandles[record.Type.Name], record.Record.Str("handle"))
	}
	response, err := nativeImportPreview(ctx, client, input, snapshot)
	if err != nil {
		return plan, err
	}
	response, err = waitNativeImport(ctx, job.Runtime{Client: client, PollInterval: interval}, response, limit)
	if err != nil {
		return plan, fmt.Errorf("native import preview stopped (job %s); it changes no records: %w", response.JobID, err)
	}
	plan.Summary, err = additiveCounts(response.Result)
	if err != nil {
		return plan, err
	}
	fresh, err := resource.FingerprintTree(ctx, client)
	if err != nil {
		return plan, err
	}
	if !reflect.DeepEqual(plan.Baseline, fresh) {
		return plan, fault.Conflict(errors.New("native tree changed while the import preview was computed; retry"))
	}
	return plan, nil
}

// requireImporter is a preflight, not a guard: the server names a missing
// importer with a 404 (api/resources/importers.py) only once the file is
// posted, and checking first saves the full-tree baseline snapshot, which is
// slow on a large tree.
func requireImporter(ctx context.Context, client *gramps.Client, extension string) error {
	response, err := client.Get(ctx, "importers/", nil)
	if err != nil {
		return err
	}
	var importers []resource.Object
	if err := jsoninput.Decode(response.Body, &importers); err != nil {
		return err
	}
	if !slices.ContainsFunc(importers, func(importer resource.Object) bool { return strings.EqualFold(importer.Str("extension"), extension) }) {
		return fault.InvalidInput(fmt.Errorf("server has no %q importer (use import formats)", extension))
	}
	return nil
}

// additiveCounts validates the native ImportResult, retaining its messages and
// any unknown fields for review.
func additiveCounts(result any) (resource.Object, error) {
	object, ok := result.(map[string]any)
	if !ok {
		return nil, errors.New("native import preview returned no record counts")
	}
	summary := resource.Object(object)
	for _, kind := range resource.Types {
		if !validNativeCount(summary.Str(kind.Name)) {
			return nil, fmt.Errorf("invalid native import %s count", kind.Name)
		}
	}
	return summary, nil
}

func additiveCountsEmpty(summary resource.Object) bool {
	return !slices.ContainsFunc(resource.Types, func(kind resource.Type) bool { return summary.Str(kind.Name) != "0" })
}

// verifyNativeAdditive proves that every reviewed existing record is unchanged
// and that no record type gained more records than the reviewed preview. An
// importer may reuse an existing record (GEDCOM reuses equal place titles), so
// fewer additions are reported rather than rejected.
func verifyNativeAdditive(ctx context.Context, client *gramps.Client, receipt ImportReceipt) (resource.Object, error) {
	plan := receipt.Plan
	if receipt.NativeResult != nil {
		actual, err := additiveCounts(receipt.NativeResult)
		if err != nil {
			return nil, err
		}
		for _, kind := range resource.Types {
			if actual.Str(kind.Name) != plan.Summary.Str(kind.Name) {
				return nil, errors.New("native importer reported different counts from the review; retain the receipt and inspect live state")
			}
		}
	}
	fingerprint, records, err := resource.SnapshotTree(ctx, client)
	if err != nil {
		return nil, err
	}
	existing, total := map[string]bool{}, 0
	for kind, handles := range plan.BaselineHandles {
		for _, handle := range handles {
			existing[kind+"/"+handle] = true
			total++
		}
	}
	kept, added := []resource.RecordSnapshot{}, map[string]int{}
	for _, kind := range resource.Types {
		added[kind.Name] = 0
	}
	for _, record := range records {
		if existing[record.Type.Name+"/"+record.Record.Str("handle")] {
			kept = append(kept, record)
		} else {
			added[record.Type.Name]++
		}
	}
	if len(kept) != total {
		return nil, errors.New("existing native records are missing after the additive import; inspect live state")
	}
	digest, err := resource.FingerprintRecords(kept)
	if err != nil {
		return nil, err
	}
	if digest != plan.Baseline.SHA256 {
		return nil, errors.New("existing native records changed after the additive import review; inspect live state")
	}
	reviewed, exact := map[string]int{}, true
	for _, kind := range resource.Types {
		count, err := strconv.Atoi(plan.Summary.Str(kind.Name))
		if err != nil {
			return nil, err
		}
		reviewed[kind.Name] = count
		if added[kind.Name] > count {
			return nil, fmt.Errorf("native tree gained %d %s, more than the %d reviewed; inspect live state", added[kind.Name], kind.Name, count)
		}
		exact = exact && added[kind.Name] == count
	}
	return resource.Object{"existing_unchanged": true, "added": added, "reviewed": reviewed, "counts_match": exact, "snapshot": fingerprint}, nil
}
