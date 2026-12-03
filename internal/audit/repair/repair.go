// Package repair records reviewed audit findings in native task descriptions
// and applies the guarded mechanical repairs some findings support. Every
// preview and execution rechecks the selected findings with a fresh audit.
package repair

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// Selection names explicitly reviewed audit findings in the scope that
// reports them. Every preview and execution rechecks them with a fresh,
// complete audit of that scope.
type Selection struct {
	Scope audit.AuditOptions
	IDs   []string
}

func (s Selection) Validate() error {
	if len(s.IDs) == 0 {
		return fault.InvalidInput(errors.New("name one or more finding IDs from audit run or people review"))
	}
	for _, id := range s.IDs {
		if resource.ValidateItemSelector(id) != nil {
			return fault.InvalidInput(fmt.Errorf("finding %q must be a sha256: finding ID", id))
		}
	}
	return s.Scope.Validate()
}

// TaskOptions records selected findings in a native task description.
// An open task whose description already names a selected finding, or the
// explicitly selected Task, is extended instead of creating another task.
type TaskOptions struct {
	Findings                            Selection
	Task, Title, Text, Priority, Expect string
	DryRun                              bool
}

func (o TaskOptions) Validate() error {
	if err := o.Findings.Validate(); err != nil {
		return err
	}
	return o.review().Validate()
}

// review binds the task to its dry run: findings are review candidates, so
// every write needs the reviewed hash.
func (o TaskOptions) review() write.Review {
	return write.Review{Expect: o.Expect, DryRun: o.DryRun, Required: true}
}

// Options supplies reviewed values for repairs that require them.
type Options struct {
	Findings                                              Selection
	Place, Citation                                       string
	Date, DateQualification, OriginalFilename, Provenance string
	Expect                                                string
	DryRun                                                bool
}

func (o Options) Validate() error {
	if err := o.Findings.Validate(); err != nil {
		return err
	}
	if len(o.Findings.IDs) != 1 {
		return fault.InvalidInput(errors.New("repair one finding at a time"))
	}
	return o.review().Validate()
}

// review binds the repair to its dry run: findings are review candidates, so
// every write needs the reviewed hash.
func (o Options) review() write.Review {
	return write.Review{Expect: o.Expect, DryRun: o.DryRun, Required: true}
}

// Task creates or extends the task describing the selected findings.
func Task(ctx context.Context, runtime write.Runtime, options TaskOptions) (write.MutationResult, error) {
	if err := options.Validate(); err != nil {
		return write.MutationResult{}, err
	}
	return runtime.ApplyReviewedMutation(ctx, options.review(), "findings, task or tree changed since review; no write sent", func(ctx context.Context, client *gramps.Client) (write.MutationPlan, string, error) {
		findings, err := recheckFindings(ctx, client, options.Findings)
		if err != nil {
			return write.MutationPlan{}, "", err
		}
		plan, err := planFindingTask(ctx, resource.NewLookup(client), client, options, findings)
		if err != nil {
			return write.MutationPlan{}, "", err
		}
		hash, err := findingReviewHash(ctx, client, plan, findings)
		return plan, hash, err
	})
}

// Apply applies one finding's guarded mechanical repair.
func Apply(ctx context.Context, runtime write.Runtime, options Options) (write.MutationResult, error) {
	if err := options.Validate(); err != nil {
		return write.MutationResult{}, err
	}
	return runtime.ApplyReviewedMutation(ctx, options.review(), "finding, records or tree changed since review; no write sent", func(ctx context.Context, client *gramps.Client) (write.MutationPlan, string, error) {
		findings, err := recheckFindings(ctx, client, options.Findings)
		if err != nil {
			return write.MutationPlan{}, "", err
		}
		plan, err := options.plan(ctx, resource.NewLookup(client), findings[0])
		if err != nil {
			return write.MutationPlan{}, "", err
		}
		hash, err := findingReviewHash(ctx, client, plan, findings)
		return plan, hash, err
	})
}

func (o Options) plan(ctx context.Context, lookup *resource.Lookup, finding audit.AuditFinding) (write.MutationPlan, error) {
	input, err := o.input(finding)
	if err != nil {
		return write.MutationPlan{}, err
	}
	if finding.Rule != audit.RulePersonAlternateRedundant {
		return write.PlanMutation(ctx, lookup, input)
	}
	return write.PlanPrepared(ctx, lookup, input, func(_ context.Context, _ *resource.Lookup, person resource.Object) (resource.Object, error) {
		hash, err := resource.ItemSelector(person)
		if err != nil {
			return nil, err
		}
		if hash != finding.Records[0].RecordHash {
			return nil, fault.StaleReview(errors.New("person changed during the audit repair; repeat inspection"))
		}
		names, _, err := resource.WithoutRedundantAlternateNames(person)
		if err != nil {
			return nil, err
		}
		person["alternate_names"] = names
		return person, nil
	})
}

// recheckFindings audits the selected scope afresh, without acceptance
// filtering or truncation, and returns the named findings in selection order.
func recheckFindings(ctx context.Context, client *gramps.Client, selection Selection) ([]audit.AuditFinding, error) {
	recheck, err := audit.NewReader(client).Recheck(ctx, selection.Scope, selection.IDs)
	if err != nil {
		return nil, err
	}
	if len(recheck.Missing) > 0 {
		return nil, fault.StaleReview(fmt.Errorf("a fresh audit of the selected scope does not report %s; repeat inspection", strings.Join(recheck.Missing, ", ")))
	}
	return recheck.Findings, nil
}

// findingReviewHash binds the planned writes to the rechecked findings,
// including their records' content hashes and observed details.
func findingReviewHash(ctx context.Context, client *gramps.Client, plan write.MutationPlan, findings []audit.AuditFinding) (string, error) {
	mutation, err := write.MutationReviewHash(ctx, client, plan)
	if err != nil {
		return "", err
	}
	return planmodel.Hash(resource.Object{"mutation": mutation, "findings": findings})
}

// findingRecords omits the linked citation, source and note context that a
// media-metadata-review finding names only to bind its content hashes.
func findingRecords(finding audit.AuditFinding) []audit.FindingRecord {
	records := slices.Clone(finding.Records)
	if finding.Rule == audit.RuleMediaMetadataReview {
		records = slices.DeleteFunc(records, func(ref audit.FindingRecord) bool { return ref.Type != resource.Media.Singular })
	}
	return records
}

func planFindingTask(ctx context.Context, lookup *resource.Lookup, client *gramps.Client, options TaskOptions, findings []audit.AuditFinding) (write.MutationPlan, error) {
	scope := options.Findings.Scope
	subjects := slices.Clone(scope.Subjects)
	for _, source := range scope.Sources {
		subjects = append(subjects, "source:"+source)
	}
	blocks, rules, ids := []string{}, []string{}, []string{}
	for _, finding := range findings {
		block, err := findingDescription(scope, finding)
		if err != nil {
			return write.MutationPlan{}, err
		}
		blocks = append(blocks, block)
		if !slices.Contains(rules, string(finding.Rule)) {
			rules = append(rules, string(finding.Rule))
		}
		for _, ref := range findingRecords(finding) {
			subjects = append(subjects, ref.Type+":handle:"+ref.Handle)
			if id := ref.Type + " " + ref.GrampsID; !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	// Notes and other records without note lists cannot be task subjects.
	subjects = slices.DeleteFunc(subjects, func(subject string) bool {
		_, _, err := resource.EvidenceSubject(resource.Notes, subject)
		return err != nil
	})
	task, description, err := findingTaskDescription(ctx, lookup, client, options.Task, findings)
	if err != nil {
		return write.MutationPlan{}, err
	}
	if task == nil {
		text := strings.Join(blocks, "\n\n")
		if strings.TrimSpace(options.Text) != "" {
			text += "\n\n" + strings.TrimSpace(options.Text)
		}
		title := options.Title
		if strings.TrimSpace(title) == "" {
			title = "Review " + strings.Join(rules, ", ")
			if len(ids) > 3 {
				ids = append(ids[:3], "…")
			}
			if len(ids) > 0 {
				title += ": " + strings.Join(ids, ", ")
			}
		}
		return write.PlanTask(ctx, lookup, "", planmodel.TaskInput{Title: &title, Text: &text, Priority: options.Priority, Subjects: &subjects})
	}
	// Extend the existing description only with what it lacks.
	existing := description.Obj("text").Str("string")
	text := existing
	for i, finding := range findings {
		if !strings.Contains(existing, finding.ID) {
			text += "\n\n" + blocks[i]
		}
	}
	if extra := strings.TrimSpace(options.Text); extra != "" && !strings.Contains(existing, extra) {
		text += "\n\n" + extra
	}
	input := planmodel.TaskInput{Priority: options.Priority, DescriptionNote: description.Str("handle")}
	if text != existing {
		input.Text = &text
	}
	if strings.TrimSpace(options.Title) != "" {
		input.Title = &options.Title
	}
	plan := write.MutationPlan{Result: write.MutationResult{Kind: resource.Sources, Record: task}, Steps: []write.Step{}, RecordStep: -1}
	if input.Text != nil || input.Title != nil || input.Priority != "" {
		if plan, err = write.PlanTask(ctx, lookup, "handle:"+task.Str("handle"), input); err != nil {
			return write.MutationPlan{}, err
		}
	}
	targets, err := write.ResolveSubjects(ctx, lookup, subjects)
	if err != nil {
		return write.MutationPlan{}, err
	}
	// A selected source scope may be the task itself.
	targets = slices.DeleteFunc(targets, func(subject write.Subject) bool {
		return subject.Kind == resource.Sources && subject.Record.Str("handle") == task.Str("handle")
	})
	links, err := write.NoteLinkSteps(description.Str("handle"), targets)
	if err != nil {
		return write.MutationPlan{}, err
	}
	plan.Steps = append(plan.Steps, links...)
	plan.Result.Linked = targets
	return plan, nil
}

// findingTaskDescription selects the task and To Do description to extend:
// the explicitly named task's only description, or the single open task
// description already naming a selected finding. Nil means a new task.
func findingTaskDescription(ctx context.Context, lookup *resource.Lookup, client *gramps.Client, ref string, findings []audit.AuditFinding) (resource.Object, resource.Object, error) {
	notes := resource.Notes
	if ref != "" {
		task, err := resource.FindTask(ctx, lookup, ref)
		if err != nil {
			return nil, nil, err
		}
		descriptions, err := resource.TaskDescriptions(ctx, lookup, task)
		if err != nil {
			return nil, nil, err
		}
		if len(descriptions) != 1 {
			return nil, nil, fault.InvalidInput(fmt.Errorf("task %s has %d To Do descriptions; edit it with tasks edit", ref, len(descriptions)))
		}
		return task, descriptions[0], nil
	}
	headers, err := resource.ReadUnfinishedTaskHeaders(ctx, client)
	if err != nil {
		return nil, nil, err
	}
	handles := []string{}
	for _, header := range headers {
		handles = append(handles, resource.HandleValues(header, "note_list")...)
	}
	if err := lookup.Batch(ctx, notes, handles); err != nil {
		return nil, nil, err
	}
	var task, description resource.Object
	matched := []string{}
	for _, header := range headers {
		descriptions, err := resource.TaskDescriptions(ctx, lookup, header)
		if err != nil {
			return nil, nil, err
		}
		for _, note := range descriptions {
			text := note.Obj("text").Str("string")
			if slices.ContainsFunc(findings, func(finding audit.AuditFinding) bool { return strings.Contains(text, finding.ID) }) {
				task, description = header, note
				matched = append(matched, header.Str("gramps_id"))
			}
		}
	}
	if len(matched) > 1 {
		return nil, nil, fault.InvalidInput(fmt.Errorf("several open task descriptions name the selected findings (%s); select one with --task", strings.Join(matched, ", ")))
	}
	if task == nil {
		return nil, nil, nil
	}
	task, err = resource.FindTask(ctx, lookup, "handle:"+task.Str("handle"))
	return task, description, err
}

// findingDescription renders a finding with the scope that reports it, its
// records' reviewed content hashes, observed details and suggestion. Details
// print with sorted members, so a task's text does not depend on Go types.
func findingDescription(scope audit.AuditOptions, finding audit.AuditFinding) (string, error) {
	canonical, err := resource.ObjectOf(finding.Details)
	if err != nil {
		return "", err
	}
	details, err := resource.EncodeText(canonical)
	if err != nil {
		return "", err
	}
	args := []string{"audit", "run"}
	if scope.All {
		args = append(args, "--all")
	}
	for _, subject := range scope.Subjects {
		args = append(args, "--subject", subject)
	}
	for _, source := range scope.Sources {
		args = append(args, "--source", source)
	}
	args = append(args, "--rule", string(finding.Rule))
	lines := []string{
		fmt.Sprintf("Audit finding %s (%s, %s)", finding.ID, finding.Rule, finding.Kind),
		"Recheck: " + strings.Join(args, " "),
	}
	for _, ref := range finding.Records {
		lines = append(lines, fmt.Sprintf("Record: %s %s %q (handle %s, %s)", ref.Type, ref.GrampsID, ref.Label, ref.Handle, ref.RecordHash))
	}
	lines = append(lines, "Details: "+details, "Suggestion: "+finding.Suggestion)
	return strings.Join(lines, "\n"), nil
}

// input selects the record to repair and accepts only values relevant to its finding.
func (o Options) input(finding audit.AuditFinding) (write.MutationInput, error) {
	records := findingRecords(finding)
	eventFlags, mediaFlags := o.Place+o.Citation != "", o.Date+o.DateQualification+o.OriginalFilename+o.Provenance != ""
	switch rule := finding.Rule; rule {
	case audit.RulePersonAlternateRedundant:
		if eventFlags || mediaFlags {
			return write.MutationInput{}, fault.InvalidInput(errors.New("person-alternate-name-redundant repair takes no replacement values"))
		}
		return write.MutationInput{Kind: resource.People, Ref: "handle:" + records[0].Handle}, nil
	case audit.RuleEventPlaceEmpty:
		if o.Place == "" || o.Citation == "" || mediaFlags {
			return write.MutationInput{}, fault.InvalidInput(errors.New("event-place-empty repair takes only --place and --citation naming the existing evidence that states the location"))
		}
		return write.MutationInput{Kind: resource.Events, Ref: "handle:" + records[0].Handle, Fields: resource.Object{"place": o.Place}, Adds: []string{"citation_list=" + o.Citation}}, nil
	case audit.RuleMediaMetadataReview:
		if eventFlags || !mediaFlags {
			return write.MutationInput{}, fault.InvalidInput(errors.New("media-metadata-review repair takes --date, --date-qualification, --original-filename or --provenance"))
		}
		missing, _ := finding.Details["missing"].([]string)
		input := write.MutationInput{Kind: resource.Media, Ref: "handle:" + records[0].Handle, Fields: resource.Object{}}
		for _, item := range []struct{ flag, value, missing, attribute string }{
			{"--date", o.Date, "date", ""},
			{"--date-qualification", o.DateQualification, "date", resource.DateQualificationAttribute},
			{"--original-filename", o.OriginalFilename, "original_filename", resource.OriginalFilenameAttribute},
			{"--provenance", o.Provenance, "provenance", resource.ProvenanceAttribute},
		} {
			if item.value == "" {
				continue
			}
			if !slices.Contains(missing, item.missing) {
				return write.MutationInput{}, fault.InvalidInput(fmt.Errorf("the finding does not report missing %s; review %s with media edit instead", item.missing, item.flag))
			}
			if item.attribute == "" {
				input.Fields["date"] = item.value
			} else {
				input.Attributes.Set = append(input.Attributes.Set, item.attribute+"="+item.value)
			}
		}
		return input, nil
	default:
		return write.MutationInput{}, fault.InvalidInput(fmt.Errorf("%s has no mechanical repair; follow its suggestion with typed edits, merges or uploads, or record it with audit task", rule))
	}
}
