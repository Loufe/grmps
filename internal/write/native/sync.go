package native

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/stagedfile"
	"github.com/Loufe/grmps/internal/write"
)

// Native synchronization replays the complete, internally consistent remote
// half of a desktop Gramps transaction. It does not guess identities or merge
// independent trees. The protocol is the upstream GrampsWebSync commit method:
// https://github.com/gramps-project/addons-source/tree/maintenance/gramps60/GrampsWebSync
func prepareNativeSync(ctx context.Context, client *gramps.Client, input ImportInput, snapshot *stagedfile.Snapshot) (ImportPlan, error) {
	plan := ImportPlan{Input: input, Original: snapshot.Original().FileDigest}
	var err error
	plan.Identity, err = nativeImportIdentity(ctx, client, input)
	if err != nil {
		return plan, err
	}
	if _, err := strconv.ParseUint(input.FromTransaction, 10, 64); err != nil {
		return plan, errors.New("native synchronization requires an exact nonnegative --baseline transaction ID")
	}
	reader, err := snapshot.OpenBody()
	if err != nil {
		return plan, err
	}
	body, err := fileinput.ReadAll(ctx, reader, fileinput.MaxBufferedInputBytes)
	err = errors.Join(err, reader.Close())
	if err != nil {
		return plan, fmt.Errorf("read desktop synchronization input: %w", err)
	}
	if jsoninput.DecodeStrict(body, &plan.Transactions) != nil || plan.Transactions == nil {
		return plan, errors.New("desktop synchronization input must be one array of complete native transactions")
	}
	plan.Baseline, plan.TreeBefore, err = resource.SnapshotTree(ctx, client)
	if err != nil {
		return plan, err
	}
	if plan.Baseline.Transaction != input.FromTransaction {
		return plan, errors.New("native transaction baseline differs; download/review the current tree before synchronization")
	}
	plan.TreeBefore, err = nativeSyncRawSnapshots(ctx, client, plan.TreeBefore, plan.Transactions)
	if err != nil {
		return plan, err
	}
	fresh, err := resource.FingerprintTree(ctx, client)
	if err != nil {
		return plan, err
	}
	if fresh.SHA256 != plan.Baseline.SHA256 || fresh.Transaction != plan.Baseline.Transaction {
		return plan, fault.Conflict(errors.New("native tree changed during desktop protocol inspection; retry"))
	}
	_, changes, err := nativeSyncTarget(plan, true)
	if err != nil {
		return plan, err
	}
	// The summary is saved as decoded JSON, as a loaded plan holds it.
	plan.Summary, err = resource.ObjectOf(syncSummary{Baseline: input.FromTransaction, Transactions: len(plan.Transactions), ChangedRecords: len(changes), NoOp: len(changes) == 0, Changes: changes})
	return plan, err
}

// syncSummary is a desktop synchronization's review: the baseline transaction, how many transactions it replays and records it changes, whether it changes nothing and each record's changes.
type syncSummary struct {
	Baseline       string                 `json:"baseline"`
	Transactions   int                    `json:"transactions"`
	ChangedRecords int                    `json:"changed_records"`
	NoOp           bool                   `json:"no_op"`
	Changes        []planmodel.RecordDiff `json:"changes"`
}

func nativeSyncTarget(plan ImportPlan, validate bool) (map[string]resource.RecordSnapshot, []planmodel.RecordDiff, error) {
	final, changes, err := write.TransactionTarget(plan.TreeBefore, plan.Transactions)
	if err != nil {
		return nil, nil, err
	}
	if validate {
		if err := validateNativeSyncReferences(final); err != nil {
			return nil, nil, err
		}
	}
	return final, changes, nil
}

func verifyNativeSync(ctx context.Context, client *gramps.Client, plan ImportPlan) (resource.Object, error) {
	expected, _, err := nativeSyncTarget(plan, false)
	if err != nil {
		return nil, err
	}
	fingerprint, records, err := resource.SnapshotTree(ctx, client)
	if err != nil {
		return nil, err
	}
	if len(expected) != len(records) {
		return nil, errors.New("native synchronized tree has unexpected added or missing records; its fence was retained")
	}
	records, err = nativeSyncRawSnapshots(ctx, client, records, plan.Transactions)
	if err != nil {
		return nil, err
	}
	for _, actual := range records {
		key := actual.Type.Name + "/" + actual.Record.Str("handle")
		before, found := expected[key]
		if !found {
			return nil, fmt.Errorf("unexpected native synchronized record %s", key)
		}
		field, err := write.SnapshotDifference(before.Record, actual.Record, true)
		if err != nil {
			return nil, err
		}
		if field != "" {
			return nil, fmt.Errorf("native synchronized record %s differs at %s; inspect job/history before retrying", key, actual.Type.Kind().FieldLabel(field))
		}
	}
	fresh, err := resource.FingerprintTree(ctx, client)
	if err != nil {
		return nil, err
	}
	if fresh.SHA256 != fingerprint.SHA256 || fresh.Transaction != fingerprint.Transaction {
		return nil, fault.Conflict(errors.New("native tree changed during synchronization readback"))
	}
	return resource.Object{"snapshot": fingerprint, "records_match_transactions": true, "verified_records": len(records), "media_files_verified": false, "desktop_applied": false, "baseline_before": plan.Baseline.Transaction, "baseline_after": fingerprint.Transaction}, nil
}

func nativeSyncRawSnapshots(ctx context.Context, client *gramps.Client, records []resource.RecordSnapshot, transactions []resource.Object) ([]resource.RecordSnapshot, error) {
	targets := map[string]bool{}
	for _, transaction := range transactions {
		if kind, found := resource.Find(strings.ToLower(transaction.Str("_class"))); found {
			targets[kind.Name+"/"+transaction.Str("handle")] = true
		}
	}
	for i, record := range records {
		if targets[record.Type.Name+"/"+record.Record.Str("handle")] {
			state, err := endpoint.NativeRawRecord(ctx, client, record.Type, record.Record)
			if err != nil {
				return nil, err
			}
			records[i].Record = state
		}
	}
	return records, nil
}

// nativeSyncRule checks one invariant of a proposed tree, visiting records in
// the sorted key order it is given so the first violation is deterministic.
type nativeSyncRule func(records map[string]resource.RecordSnapshot, keys []string) error

// nativeSyncRules run in order; reference resolution precedes the
// membership rules that read the referenced records.
var nativeSyncRules = []nativeSyncRule{checkSyncGrampsIDs, checkSyncReferences, checkSyncVitalIndexes, checkSyncPersonMemberships, checkSyncFamilyMemberships}

// The native raw endpoint does not maintain links or primary indexes. Verify
// the complete proposed tree before dispatch rather than repairing records in
// a desktop transaction whose unknown fields must survive unchanged.
func validateNativeSyncReferences(records map[string]resource.RecordSnapshot) error {
	keys := slices.Sorted(maps.Keys(records))
	for _, rule := range nativeSyncRules {
		if err := rule(records, keys); err != nil {
			return err
		}
	}
	return nil
}

// checkSyncGrampsIDs requires a unique Gramps ID on every record except tags.
func checkSyncGrampsIDs(records map[string]resource.RecordSnapshot, keys []string) error {
	ids := map[string]string{}
	for _, key := range keys {
		item := records[key]
		if item.Type == resource.Tags {
			continue
		}
		id := item.Record.Str("gramps_id")
		if id == "" {
			return fmt.Errorf("native synchronization requires a Gramps ID on %s", key)
		}
		identity := item.Type.Name + "/" + id
		if previous, found := ids[identity]; found {
			return fmt.Errorf("native synchronization duplicates Gramps ID %s between %s and %s", identity, previous, key)
		}
		ids[identity] = key
	}
	return nil
}

func syncRecordExists(records map[string]resource.RecordSnapshot, kind resource.Type, handle string) error {
	if _, found := records[kind.Name+"/"+handle]; !found {
		return fmt.Errorf("native synchronization leaves dangling %s reference %s", kind.Singular, handle)
	}
	return nil
}

// checkSyncReferences requires every record reference to resolve.
func checkSyncReferences(records map[string]resource.RecordSnapshot, keys []string) error {
	for _, key := range keys {
		if err := resource.VisitReferences(records[key].Record, resource.Type{}, func(kind resource.Type, handle string) error {
			return syncRecordExists(records, kind, handle)
		}); err != nil {
			return err
		}
	}
	return nil
}

// checkSyncVitalIndexes requires each person's birth and death indexes to be
// unset or select one of its event references.
func checkSyncVitalIndexes(records map[string]resource.RecordSnapshot, keys []string) error {
	for _, key := range keys {
		item := records[key]
		if item.Type != resource.People {
			continue
		}
		record := item.Record
		refs, _, err := record.ObjectsField("event_ref_list")
		if err != nil {
			return err
		}
		for _, field := range resource.PrimaryEventFields {
			if _, present := record[field]; !present {
				continue
			}
			index, err := strconv.Atoi(record.Str(field))
			if err != nil || index < -1 || index >= len(refs) {
				return fmt.Errorf("native synchronization has invalid %s on %s", resource.People.Kind().FieldLabel(field), record.Str("handle"))
			}
		}
	}
	return nil
}

// checkSyncPersonMemberships requires each family a person lists to name
// that person as a parent or child.
func checkSyncPersonMemberships(records map[string]resource.RecordSnapshot, keys []string) error {
	families := resource.Families
	for _, key := range keys {
		item := records[key]
		if item.Type != resource.People {
			continue
		}
		record := item.Record
		for _, field := range []string{"family_list", "parent_family_list"} {
			handles, _, err := record.HandlesField(field)
			if err != nil {
				return fmt.Errorf("native synchronization: %w", err)
			}
			for _, handle := range handles {
				if err := syncRecordExists(records, families, handle); err != nil {
					return err
				}
				family := records["families/"+handle].Record
				if field == "family_list" {
					if family.Str("father_handle") != record.Str("handle") && family.Str("mother_handle") != record.Str("handle") {
						return fmt.Errorf("native synchronization loses reciprocal parent membership in %s", handle)
					}
					continue
				}
				children, _, err := family.ObjectsField("child_ref_list")
				if err != nil {
					return err
				}
				if !slices.ContainsFunc(children, func(child resource.Object) bool { return child.Str("ref") == record.Str("handle") }) {
					return fmt.Errorf("native synchronization loses reciprocal child membership in %s", handle)
				}
			}
		}
	}
	return nil
}

// checkSyncFamilyMemberships requires each family's parents and children to
// list the family, checking members in sorted handle order.
func checkSyncFamilyMemberships(records map[string]resource.RecordSnapshot, keys []string) error {
	people := resource.People
	for _, key := range keys {
		item := records[key]
		if item.Type != resource.Families {
			continue
		}
		record := item.Record
		members := map[string]string{}
		for _, field := range []string{"father_handle", "mother_handle"} {
			if handle := record.Str(field); handle != "" {
				members[handle] = "family_list"
			}
		}
		children, _, err := record.ObjectsField("child_ref_list")
		if err != nil {
			return err
		}
		for _, child := range children {
			members[child.Str("ref")] = "parent_family_list"
		}
		for _, handle := range slices.Sorted(maps.Keys(members)) {
			field := members[handle]
			if err := syncRecordExists(records, people, handle); err != nil {
				return err
			}
			list, _, err := records["people/"+handle].Record.ArrayField(field)
			if err != nil {
				return err
			}
			if !slices.Contains(list, any(record.Str("handle"))) {
				return fmt.Errorf("native synchronization requires person %s's %s to list family %s", handle, people.Kind().FieldLabel(field), record.Str("handle"))
			}
		}
	}
	return nil
}
