package settings

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
)

type SyncTokenOptions struct {
	Action, Label, Output, Expect string
	ID                            int64
	DryRun                        bool
}

func (opts SyncTokenOptions) Validate() error {
	if opts.Action == "create" {
		// The server strips the label and checks its length. Invalid UTF-8
		// cannot be sent unchanged: JSON encoding would replace it.
		if !utf8.ValidString(opts.Label) {
			return fault.InvalidInput(errors.New("sync token label must be valid UTF-8"))
		}
		if opts.Output == "" || opts.Output == "-" {
			return fault.InvalidInput(errors.New("sync token creation requires a new private --output file; stdout is refused"))
		}
	} else if opts.Action != "revoke" || opts.ID <= 0 {
		return fault.InvalidInput(errors.New("sync token action must be create or revoke with a positive TOKEN_ID"))
	}
	return nil
}

type SyncTokenPlan struct {
	Server, Tree, User, Action, Label string
	ID                                int64
	Before                            []endpoint.SyncTokenInfo
}

func prepareSyncToken(ctx context.Context, client *gramps.Client, action, label string, id int64) (SyncTokenPlan, error) {
	plan := SyncTokenPlan{Action: action, Label: strings.TrimSpace(label), ID: id}
	var err error
	if plan.Server, plan.Tree, plan.User, err = endpoint.AccountBinding(ctx, client); err != nil {
		return plan, endpoint.CredentialRequestError(err)
	}
	if plan.User == "" {
		return plan, errors.New("native account identity unavailable")
	}
	tokens, err := endpoint.SyncTokens(ctx, client)
	if err != nil {
		return plan, err
	}
	plan.Before = endpoint.StableSyncTokens(tokens)
	for _, token := range plan.Before {
		if action == "revoke" && token.ID == id {
			plan.Label = token.Label
		}
	}
	return plan, nil
}

func explainSyncTokenError(err error) error {
	redacted := endpoint.CredentialRequestError(err)
	var api *gramps.APIError
	if errors.As(err, &api) {
		switch {
		case api.Method == "POST" && api.StatusCode == 409:
			// The server uses 409 for both duplicate labels and the device
			// limit; credential redaction deliberately hides its free text.
			return fmt.Errorf("sync token label conflicts or device limit reached; inspect auth sync-token list, revoke an unused device ID or use another label: %w", redacted)
		case api.Method == "DELETE" && api.StatusCode == 404:
			return fmt.Errorf("sync token ID not found; inspect auth sync-token list: %w", redacted)
		}
	}
	return redacted
}

func (plan SyncTokenPlan) ReviewHash() (string, error) { return planmodel.Hash(plan) }

// syncTokenPreview is a sync token dry run: the device and the account and tree it belongs to.
type syncTokenPreview struct {
	write.PreviewHead
	syncTokenValue
	Server string `json:"server"`
	Tree   string `json:"tree"`
	User   string `json:"user"`
}

func (v syncTokenPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(v.syncTokenValue)
	p.Fields(output.Field("Tree", v.Tree), output.Field("User", v.User))
	v.RenderText(p)
	return p.Err()
}

func (plan SyncTokenPlan) Preview(hash string) output.Text {
	return syncTokenPreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, syncTokenValue: syncTokenValue{Scope: "sync", Action: plan.Action, ID: plan.ID, Label: plan.Label}, Server: plan.Server, Tree: plan.Tree, User: plan.User}
}

// syncTokenValue is a sync device created or revoked and, for a creation, whether its private file kept the credential.
type syncTokenValue struct {
	Scope  string `json:"scope"`
	Action string `json:"action"`
	ID     int64  `json:"id"`
	Label  string `json:"label"`
	*credential
}

func (r syncTokenValue) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Sync token", r.Action, r.Label)
	if r.ID != 0 {
		p.Fields(output.Field("Device ID", r.ID))
	}
	renderCredential(p, r.credential)
	return p.Err()
}

func SyncToken(ctx context.Context, runtime write.Runtime, opts SyncTokenOptions) (write.Result, error) {
	if err := opts.Validate(); err != nil {
		return write.Result{}, err
	}
	return syncTokenWrite(opts).Run(ctx, runtime, write.Review{Expect: opts.Expect, DryRun: opts.DryRun, Required: true})
}

func syncTokenWrite(opts SyncTokenOptions) write.Reviewed[SyncTokenPlan] {
	return write.Reviewed[SyncTokenPlan]{
		Prepare: func(ctx context.Context, client *gramps.Client) (SyncTokenPlan, error) {
			return prepareSyncToken(ctx, client, opts.Action, opts.Label, opts.ID)
		},
		Stale: "sync token state, account or tree changed since review; no mutation sent",
		Dispatch: func(ctx context.Context, session *write.Session, plan SyncTokenPlan) (write.Result, error) {
			if plan.Action == "revoke" {
				return applySyncToken(ctx, session, plan, nil, nil)
			}
			kept := &credential{Output: opts.Output}
			return createCredential(kept, "Private credential persistence failed; revoke this sync device ID before creating a replacement.", func(destination io.Writer) (write.Result, error) {
				return applySyncToken(ctx, session, plan, destination, kept)
			})
		},
	}
}

// applySyncToken revokes a device, or creates one and writes its credential to destination, recording in kept that it did.
func applySyncToken(ctx context.Context, session *write.Session, plan SyncTokenPlan, destination io.Writer, kept *credential) (write.Result, error) {
	value := &syncTokenValue{Scope: "sync", Action: plan.Action, ID: plan.ID, Label: plan.Label, credential: kept}
	request, status := gramps.Request{Method: "DELETE", Path: endpoint.SyncTokenPath + strconv.FormatInt(plan.ID, 10) + "/", RedactResponse: true}, planmodel.Deleted
	if plan.Action == "create" {
		if destination == nil || kept == nil {
			return write.Result{}, errors.New("a private credential destination is required")
		}
		body, err := resource.Encode(resource.Object{"label": plan.Label})
		if err != nil {
			return write.Result{}, err
		}
		request, status = gramps.Request{Method: "POST", Path: endpoint.SyncTokenPath, Body: body, RedactResponse: true}, planmodel.Created
	}
	// Revocation returns 204 once deleted and creation the stored row with its
	// one-time secret (pinned gramps-web-api api/resources/access_tokens.py:221-247),
	// so neither is read back.
	apply := &settingsApply{
		Requests: []gramps.Request{request},
		Explain:  explainSyncTokenError,
		Affected: []planmodel.Record{{Type: "access_token", Handle: strconv.FormatInt(plan.ID, 10), Outcome: status}},
		Value:    value,
		Recovery: "Inspect auth sync-token list and the private credential file before repeating. Do not repeat an uncertain create; revoke only its selected sync device ID if the one-time credential was lost.",
		Details:  value,
	}
	if plan.Action == "create" {
		apply.Read = func(_ context.Context, response *gramps.Response) (any, error) {
			var created struct {
				endpoint.SyncTokenInfo
				Token string `json:"token"`
			}
			if jsoninput.Decode(response.Body, &created) != nil || created.Token == "" || created.ID <= 0 {
				return nil, errors.New("native sync response omitted a usable device credential")
			}
			value.ID, value.Label = created.ID, created.Label
			apply.Affected[0].Handle = strconv.FormatInt(created.ID, 10)
			secret, err := resource.Encode(gramps.Tokens{Sync: created.Token})
			if err != nil {
				return nil, errors.New("cannot encode private sync credential")
			}
			n, err := destination.Write(secret)
			if err != nil || n != len(secret) {
				return nil, errors.New("cannot write private sync credential")
			}
			kept.Saved = true
			return nil, nil
		}
	}
	return applySettings(ctx, session, apply)
}
