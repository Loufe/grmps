package settings

import (
	"context"
	"io"
	"reflect"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
)

type ResearcherOptions struct {
	Patch  resource.Object
	DryRun bool
	Expect string
}

type ResearcherPlan struct {
	Server, Tree         string
	Before, After, Patch resource.Object
}

func prepareResearcher(ctx context.Context, client *gramps.Client, patch resource.Object) (ResearcherPlan, error) {
	var plan ResearcherPlan
	if err := endpoint.ValidateResearcherPatch(patch); err != nil {
		return plan, err
	}
	var err error
	plan.Server, plan.Tree, err = endpoint.Binding(ctx, client)
	if err != nil {
		return plan, err
	}
	plan.Before, err = endpoint.Researcher(ctx, client)
	if err != nil {
		return plan, err
	}
	plan.After, err = resource.Clone(plan.Before)
	if err != nil {
		return plan, err
	}
	plan.Patch, err = resource.Clone(patch)
	if err != nil {
		return plan, err
	}
	for key, value := range plan.Patch {
		plan.After[key] = value
	}
	return plan, nil
}

func (plan ResearcherPlan) ReviewHash() (string, error) { return planmodel.Hash(plan) }

// researcherPreview is a researcher metadata dry run: the metadata before and after and the fields that change.
type researcherPreview struct {
	write.PreviewHead
	Before  resource.Object   `json:"before"`
	After   resource.Object   `json:"after"`
	Changes []resource.Object `json:"changes"`
}

func (v researcherPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(researcherValue{Record: v.After})
	p.Document(planmodel.RecordDiff{Changes: v.Changes})
	v.RenderText(p)
	return p.Err()
}

type researcherValue struct {
	Record resource.Object `json:",embed"`
}

func (r researcherValue) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Researcher", r.Record.Str("name"))
	p.Fields(output.Field("Address", r.Record.Str("address")), output.Field("City", r.Record.Str("city")),
		output.Field("State", r.Record.Str("state")), output.Field("Postal code", r.Record.Str("postal")),
		output.Field("Country", r.Record.Str("country")), output.Field("Phone", r.Record.Str("phone")),
		output.Field("Email", r.Record.Str("email")))
	return p.Err()
}

func (plan ResearcherPlan) Preview(hash string) output.Text {
	return researcherPreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, Before: plan.Before, After: plan.After, Changes: resource.Changes(plan.Before, plan.After)}
}

func researcherWrite(patch resource.Object) write.Reviewed[ResearcherPlan] {
	return write.Reviewed[ResearcherPlan]{
		Prepare: func(ctx context.Context, client *gramps.Client) (ResearcherPlan, error) {
			return prepareResearcher(ctx, client, patch)
		},
		Stale:    "researcher metadata or tree changed since review; no write sent",
		Dispatch: applyResearcher,
	}
}

func EditResearcher(ctx context.Context, runtime write.Runtime, options ResearcherOptions) (write.Result, error) {
	return researcherWrite(options.Patch).Run(ctx, runtime, write.Review{Expect: options.Expect, DryRun: options.DryRun, Required: true})
}

func applyResearcher(ctx context.Context, session *write.Session, plan ResearcherPlan) (write.Result, error) {
	if reflect.DeepEqual(plan.Before, plan.After) {
		return write.NoChange(researcherValue{Record: plan.Before}), nil
	}
	body, err := resource.Encode(plan.Patch)
	if err != nil {
		return write.Result{}, err
	}
	return applySettings(ctx, session, &settingsApply{
		// The PUT stores the patch and returns the stored researcher
		// (gramps-web-api 3.26.0 api/resources/metadata.py:371-401), so it is
		// not read back.
		Requests: []gramps.Request{{Method: "PUT", Path: "metadata/researcher/", Body: body}},
		Affected: []planmodel.Record{{Type: "researcher", Handle: plan.Tree, Outcome: planmodel.Updated}},
		Value:    researcherValue{Record: plan.After},
		Diff:     []planmodel.RecordDiff{{RecordRef: resource.RecordRef{Type: "researcher", Handle: plan.Tree}, Changes: resource.Changes(plan.Before, plan.After)}},
		Recovery: "Inspect researcher get before retrying; native tree metadata does not have a record transaction receipt.",
		Details:  settingIntent{Intended: plan.After},
	})
}
