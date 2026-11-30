package settings

import (
	"context"
	"errors"
	"io"
	"net/url"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
)

type NameSettingsPlan struct {
	Mutation write.MutationPlan
	Formats  []resource.Object
	Hash     string
}

func prepareNameSettings(ctx context.Context, client *gramps.Client, ref string, settings endpoint.NameSettings) (NameSettingsPlan, error) {
	var plan NameSettingsPlan
	var err error
	if settings.Format != nil {
		plan.Formats, err = endpoint.NameFormats(ctx, client)
		if err != nil {
			return plan, err
		}
		format, err := endpoint.NameFormat(plan.Formats, *settings.Format)
		if err != nil {
			return plan, err
		}
		if format["active"] != true {
			return plan, errors.New("inactive name formats fall back to the native default; select an active format")
		}
	}
	plan.Mutation, err = write.PlanPrepared(ctx, resource.NewLookup(client), write.MutationInput{Kind: resource.People, Ref: ref}, func(_ context.Context, _ *resource.Lookup, person resource.Object) (resource.Object, error) {
		return person, endpoint.EditNameSettings(person, settings)
	})
	if err != nil {
		return plan, err
	}
	mutationHash, err := write.MutationReviewHash(ctx, client, plan.Mutation)
	if err != nil {
		return plan, err
	}
	plan.Hash, err = planmodel.Hash(resource.Object{"mutation": mutationHash, "formats": plan.Formats, "selector": settings.Selector})
	return plan, err
}

type NameGroupPlan struct {
	Server, Tree, Surname, Group string
	Before, After                []resource.Object
	Mapping                      resource.Object
	Changed                      bool
}

func prepareNameGroup(ctx context.Context, client *gramps.Client, surname, group string) (NameGroupPlan, error) {
	plan := NameGroupPlan{Surname: surname, Group: group}
	if err := endpoint.NameGroupSegment(surname); err != nil {
		return plan, err
	}
	if err := endpoint.NameGroupSegment(group); err != nil {
		return plan, err
	}
	var err error
	plan.Server, plan.Tree, err = endpoint.Binding(ctx, client)
	if err != nil {
		return plan, err
	}
	plan.Before, err = endpoint.NameGroups(ctx, client)
	if err != nil {
		return plan, err
	}
	plan.Mapping, err = endpoint.NameGroup(ctx, client, surname)
	if err != nil {
		return plan, err
	}
	index := slices.IndexFunc(plan.Before, func(value resource.Object) bool { return value.Str("surname") == surname })
	if index < 0 && plan.Mapping.Str("group") != surname || index >= 0 && plan.Before[index].Str("group") != plan.Mapping.Str("group") {
		return plan, fault.Conflict(errors.New("surname mapping changed while its catalog was inspected; retry inspection"))
	}
	plan.Changed = plan.Mapping.Str("group") != group
	body, err := resource.Encode(plan.Before)
	if err != nil {
		return plan, err
	}
	if err = jsoninput.Decode(body, &plan.After); err != nil {
		return plan, err
	}
	if plan.Changed {
		index := slices.IndexFunc(plan.After, func(value resource.Object) bool { return value.Str("surname") == surname })
		if index >= 0 {
			plan.After[index]["group"] = group
		} else {
			plan.After = append(plan.After, resource.Object{"surname": surname, "group": group})
		}
		slices.SortFunc(plan.After, func(a, b resource.Object) int { return strings.Compare(a.Str("surname"), b.Str("surname")) })
	}
	return plan, nil
}

func (plan NameGroupPlan) ReviewHash() (string, error) { return planmodel.Hash(plan) }

// nameGroupPreview is a surname group dry run: the mapping before and after and the whole catalog of mappings before and after.
type nameGroupPreview struct {
	write.PreviewHead
	nameGroupValue
	Changed       bool              `json:"changed"`
	CatalogBefore []resource.Object `json:"catalog_before"`
	CatalogAfter  []resource.Object `json:"catalog_after"`
}

func (v nameGroupPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(v.nameGroupValue)
	p.Fields(output.Field("Changes planned", v.Changed))
	v.RenderText(p)
	return p.Err()
}

func (plan NameGroupPlan) Preview(hash string) output.Text {
	return nameGroupPreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, nameGroupValue: plan.value(), Changed: plan.Changed, CatalogBefore: plan.Before, CatalogAfter: plan.After}
}

// nameGroupValue is a surname's new group and its previous mapping, which keeps an unreviewed change reversible from its output.
type nameGroupValue struct {
	Surname string          `json:"surname"`
	Group   string          `json:"group"`
	Before  resource.Object `json:"before"`
}

func (r nameGroupValue) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Surname group for", r.Surname)
	group := r.Group
	if group == "" {
		group = "(none)"
	}
	p.Fields(output.Field("Group", group), output.Field("Previous group", r.Before.Str("group")))
	return p.Err()
}

func (plan NameGroupPlan) value() nameGroupValue {
	return nameGroupValue{Surname: plan.Surname, Group: plan.Group, Before: plan.Mapping}
}

func nameGroupWrite(surname, group string) write.Reviewed[NameGroupPlan] {
	return write.Reviewed[NameGroupPlan]{
		Prepare: func(ctx context.Context, client *gramps.Client) (NameGroupPlan, error) {
			return prepareNameGroup(ctx, client, surname, group)
		},
		Stale:    "surname mappings or tree changed since review; no write sent",
		Dispatch: applyNameGroup,
	}
}

func applyNameGroup(ctx context.Context, session *write.Session, plan NameGroupPlan) (write.Result, error) {
	client := session.Client()
	value := plan.value()
	if !plan.Changed {
		return write.NoChange(value), nil
	}
	return applySettings(ctx, session, &settingsApply{
		Requests: []gramps.Request{{Method: "POST", Path: "name-groups/" + url.PathEscape(plan.Surname) + "/" + url.PathEscape(plan.Group)}},
		// The POST echoes its path, not the stored mapping (server gap:
		// responses without stored state).
		Read: func(ctx context.Context, _ *gramps.Response) (any, error) {
			stored, err := endpoint.NameGroups(ctx, client)
			if err != nil {
				return nil, err
			}
			mapping, err := endpoint.NameGroup(ctx, client, plan.Surname)
			return []any{stored, mapping.Str("group")}, err
		},
		Want:     []any{plan.After, plan.Group},
		Differs:  "native surname mapping readback differs from the review",
		Affected: []planmodel.Record{{Type: "name_group", Handle: plan.Surname, Outcome: planmodel.Updated}},
		Value:    value,
		Diff:     []planmodel.RecordDiff{{RecordRef: resource.RecordRef{Type: "name_group", Handle: plan.Surname}, Changes: []resource.Object{{"field": "group", "from": plan.Mapping["group"], "to": plan.Group}}}},
		Recovery: "Inspect names groups get for the surname before retrying; native mappings are not record transactions.",
		Details:  value,
	})
}

type NameGroupOptions struct {
	Surname, Group, Expect string
	DryRun                 bool
}

type NameSettingsOptions struct {
	Ref, Expect string
	Settings    endpoint.NameSettings
	DryRun      bool
}

func NameGroup(ctx context.Context, runtime write.Runtime, options NameGroupOptions) (write.Result, error) {
	return nameGroupWrite(options.Surname, options.Group).Run(ctx, runtime, write.Review{Expect: options.Expect, DryRun: options.DryRun})
}

// NameSettings previews or applies one name's display format and grouping. Its review also covers the installed name formats, which the preview lists.
func NameSettings(ctx context.Context, runtime write.Runtime, options NameSettingsOptions) (write.MutationResult, error) {
	return write.ReviewFlow[NameSettingsPlan, write.MutationResult]{
		Prepare: func(ctx context.Context, client *gramps.Client) (NameSettingsPlan, string, error) {
			plan, err := prepareNameSettings(ctx, client, options.Ref, options.Settings)
			return plan, plan.Hash, err
		},
		Stale: "person, tree or installed name formats changed since review; no write sent",
		Preview: func(plan NameSettingsPlan, hash string) (write.MutationResult, error) {
			preview, err := write.PreviewPlanned(plan.Mutation.Steps, plan.Mutation.Result.Record, hash)
			return write.MutationResult{Preview: nameSettingsPreview{StepsPreview: preview, Formats: plan.Formats}}, err
		},
		Send: func(ctx context.Context, session *write.Session, plan NameSettingsPlan) (write.MutationResult, error) {
			execution, err := session.Execute(ctx, plan.Mutation.Steps)
			if err != nil {
				return write.MutationResult{}, err
			}
			return plan.Mutation.Complete(execution), nil
		},
	}.Run(ctx, runtime, write.Review{Expect: options.Expect, DryRun: options.DryRun})
}

// nameSettingsPreview adds the installed name formats to a name settings dry run.
type nameSettingsPreview struct {
	write.StepsPreview
	Formats []resource.Object `json:"formats"`
}

func (v nameSettingsPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(v.namedFormats())
	p.Section("Name formats", len(v.Formats), func(p *output.Layout) {
		for _, format := range v.Formats {
			p.Line(format.Str("name"), format.Str("format"))
		}
	})
	return p.Err()
}

func (v nameSettingsPreview) namedFormats() write.StepsPreview {
	names := map[string]string{}
	for _, format := range v.Formats {
		names[format.Str("number")] = format.Str("name")
	}
	preview := v.StepsPreview
	preview.Steps = slices.Clone(preview.Steps)
	for i := range preview.Steps {
		preview.Steps[i].Changes = slices.Clone(preview.Steps[i].Changes)
		for j, change := range preview.Steps[i].Changes {
			path := change.Str("field")
			if !strings.HasSuffix(path, ".display_as") && !strings.HasSuffix(path, ".sort_as") {
				continue
			}
			label := func(side string) string {
				if name := names[change.Str(side)]; name != "" {
					return name
				}
				return "Format unavailable"
			}
			preview.Steps[i].Changes[j] = resource.Object{"field": path, "from": label("from"), "to": label("to")}
		}
	}
	return preview
}
