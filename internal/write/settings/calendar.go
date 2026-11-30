package settings

import (
	"context"
	"errors"
	"io"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
)

type CalendarTokenPlan struct {
	Server, Tree, User, Action string
	Before                     bool
	Rotate                     bool
}

func prepareCalendarToken(ctx context.Context, client *gramps.Client, action string, rotate bool) (CalendarTokenPlan, error) {
	plan := CalendarTokenPlan{Action: action, Rotate: rotate}
	if action != "create" && action != "revoke" {
		return plan, errors.New("invalid calendar token action")
	}
	var err error
	if plan.Server, plan.Tree, plan.User, err = endpoint.AccountBinding(ctx, client); err != nil {
		return plan, endpoint.CredentialRequestError(err)
	}
	if plan.User == "" {
		return plan, errors.New("native account identity unavailable")
	}
	plan.Before, err = endpoint.CalendarTokenStatus(ctx, client)
	if err != nil {
		return plan, err
	}
	if action == "create" && plan.Before && !rotate {
		return plan, errors.New("an active calendar token already exists; --rotate explicitly invalidates existing feed subscriptions")
	}
	if action == "revoke" && rotate {
		return plan, errors.New("--rotate applies only to token creation")
	}
	return plan, nil
}

func (plan CalendarTokenPlan) ReviewHash() (string, error) { return planmodel.Hash(plan) }

// calendarTokenPreview is a calendar token dry run: the change, whether it invalidates existing subscriptions, and the account it applies to.
type calendarTokenPreview struct {
	write.PreviewHead
	Scope                            string `json:"scope"`
	Action                           string `json:"action"`
	ActiveBefore                     bool   `json:"active_before"`
	ActiveAfter                      bool   `json:"active_after"`
	InvalidatesExistingSubscriptions bool   `json:"invalidates_existing_subscriptions"`
	Server                           string `json:"server"`
	Tree                             string `json:"tree"`
	User                             string `json:"user"`
}

func (v calendarTokenPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Calendar token", v.Action)
	p.Fields(output.Field("Tree", v.Tree), output.Field("User", v.User), output.Field("Active before", v.ActiveBefore),
		output.Field("Active after", v.ActiveAfter), output.Field("Invalidates existing subscriptions", v.InvalidatesExistingSubscriptions))
	v.RenderText(p)
	return p.Err()
}

func (plan CalendarTokenPlan) Preview(hash string) output.Text {
	return calendarTokenPreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, Scope: "anniversaries_ics", Action: plan.Action, ActiveBefore: plan.Before, ActiveAfter: plan.Action == "create", InvalidatesExistingSubscriptions: plan.Before, Server: plan.Server, Tree: plan.Tree, User: plan.User}
}

// calendarTokenValue reports whether the calendar feed token is active and whether its private file kept a created credential.
type calendarTokenValue struct {
	Scope  string `json:"scope"`
	Active bool   `json:"active"`
	*credential
}

func (r calendarTokenValue) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Calendar token")
	p.Fields(output.Field("Active", r.Active))
	renderCredential(p, r.credential)
	return p.Err()
}

func renderCredential(p *output.Layout, saved *credential) {
	if saved != nil {
		p.Fields(output.Field("Credential saved", saved.Saved), output.Field("Credential file", saved.Output))
	}
}

func applyCalendarToken(ctx context.Context, session *write.Session, plan CalendarTokenPlan, destination io.Writer, kept *credential) (write.Result, error) {
	client := session.Client()
	if plan.Action == "create" && (destination == nil || kept == nil) {
		return write.Result{}, errors.New("a private credential destination is required")
	}
	value := &calendarTokenValue{Scope: "anniversaries_ics", Active: plan.Action == "create", credential: kept}
	if plan.Action == "revoke" && !plan.Before {
		return write.NoChange(value), nil
	}
	method, status := "POST", planmodel.Created
	if plan.Action == "revoke" {
		method, status = "DELETE", planmodel.Deleted
	}
	return applySettings(ctx, session, &settingsApply{
		Requests: []gramps.Request{{Method: method, Path: endpoint.CalendarTokenPath}},
		Explain:  endpoint.CredentialRequestError,
		// The response's active flag is constant, so the status is read back
		// (server gap: responses without stored state).
		Read: func(ctx context.Context, response *gramps.Response) (any, error) {
			if plan.Action == "create" {
				var credential resource.Object
				if jsoninput.Decode(response.Body, &credential) != nil || credential["active"] != true || credential.Str("token") == "" {
					return nil, errors.New("native token response omitted a usable credential")
				}
				body, err := resource.Encode(endpoint.CalendarCredential{Version: 1, Server: plan.Server, Tree: plan.Tree, User: plan.User, Scope: "anniversaries_ics", Token: credential.Str("token")})
				if err != nil {
					return nil, errors.New("cannot encode private calendar credential")
				}
				n, err := destination.Write(body)
				if err != nil || n != len(body) {
					return nil, errors.New("cannot write private calendar credential")
				}
				kept.Saved = true
			}
			return endpoint.CalendarTokenStatus(ctx, client)
		},
		Want:     plan.Action == "create",
		Differs:  "native token readback differs from the requested state",
		Affected: []planmodel.Record{{Type: "access_token", Handle: "anniversaries_ics", Outcome: status}},
		Value:    value,
		Diff:     []planmodel.RecordDiff{{RecordRef: resource.RecordRef{Type: "access_token", Handle: "anniversaries_ics"}, Changes: []resource.Object{{"field": "active", "from": plan.Before, "to": plan.Action == "create"}}}},
		Recovery: "Inspect anniversaries token status before repeating. A newly created credential is returned once; retain its private file, or revoke and explicitly rotate again if it was lost.",
		Details:  value,
	})
}

type CalendarTokenOptions struct {
	Action, Expect, Output string
	Rotate, DryRun         bool
}

func (options CalendarTokenOptions) Validate() error {
	if options.Action == "create" && (options.Output == "" || options.Output == "-") {
		return errors.New("token creation requires a new private --output file; stdout is refused")
	}
	return nil
}

func CalendarToken(ctx context.Context, runtime write.Runtime, options CalendarTokenOptions) (write.Result, error) {
	if err := options.Validate(); err != nil {
		return write.Result{}, err
	}
	return write.Reviewed[CalendarTokenPlan]{
		Prepare: func(ctx context.Context, client *gramps.Client) (CalendarTokenPlan, error) {
			return prepareCalendarToken(ctx, client, options.Action, options.Rotate)
		},
		Stale: "calendar token state, account or tree changed since review; no mutation sent",
		Dispatch: func(ctx context.Context, session *write.Session, plan CalendarTokenPlan) (write.Result, error) {
			if options.Action == "revoke" {
				return applyCalendarToken(ctx, session, plan, nil, &credential{})
			}
			kept := &credential{Output: options.Output}
			return createCredential(kept, "Private credential persistence failed; revoke the calendar token before creating a replacement.", func(destination io.Writer) (write.Result, error) {
				return applyCalendarToken(ctx, session, plan, destination, kept)
			})
		},
	}.Run(ctx, runtime, write.Review{Expect: options.Expect, DryRun: options.DryRun, Required: true})
}
