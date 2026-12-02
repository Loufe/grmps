package settings

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
)

type AdminInput struct {
	Kind, Target, Action string
	Patch                resource.Object
	Password             string
	Remove               []string
}

func (input AdminInput) Validate() error {
	if _, err := endpoint.AdminPath(input.Kind, input.Target); err != nil {
		return err
	}
	switch input.Action {
	case "create", "edit", "set":
		if input.Kind != "tree-config" {
			if err := validateAdminPatch(input); err != nil {
				return err
			}
		}
		if input.Kind == "user" && input.Action == "create" {
			if input.Password == "" {
				return errors.New("user creation requires a nonempty password from standard input")
			}
		}
	case "delete":
		if input.Kind != "user" && input.Kind != "server-config" {
			return errors.New("native deletion is supported only for users and server settings")
		}
	case "enable", "disable":
		if input.Kind != "tree" {
			return errors.New("enable/disable requires a tree")
		}
	default:
		return errors.New("invalid administration action")
	}
	return nil
}

type AdminPlan struct {
	Identity                                     endpoint.Identity
	Kind, Target, Action, Path, Readback, Method string
	Before, After, Payload                       resource.Object
	Catalog                                      []resource.Object
	Changed                                      bool
	reviewKey                                    []byte
	passwordBinding                              string
}

func prepareAdmin(ctx context.Context, client *gramps.Client, input AdminInput, reviewKey []byte) (AdminPlan, error) {
	plan := AdminPlan{Kind: input.Kind, Target: input.Target, Action: input.Action, Payload: resource.Object{}, reviewKey: reviewKey}
	if err := input.Validate(); err != nil {
		return plan, fault.InvalidInput(err)
	}
	if len(reviewKey) != adminReviewKeySize {
		return plan, errors.New("administrative review is missing its private key")
	}
	var err error
	plan.Path, err = endpoint.AdminPath(input.Kind, input.Target)
	if err != nil {
		return plan, err
	}
	plan.Readback = input.Target
	plan.Identity, err = endpoint.AdminIdentity(ctx, client)
	if err != nil {
		return plan, err
	}
	if err := readAdminTarget(ctx, client, &plan, input); err != nil {
		return plan, err
	}
	if input.Kind == "user" && input.Target == "-" {
		plan.Readback = plan.Identity.UserName()
	}
	if err := treePermissions(plan, input); err != nil {
		return plan, err
	}
	// Validate has already restricted each action to its supported kinds.
	switch input.Action {
	case "delete":
		plan.Method, plan.Changed = "DELETE", plan.Before != nil
		return plan, nil
	case "enable", "disable":
		return plan, planAdminToggle(&plan, input.Action)
	}
	return plan, planAdminFields(&plan, input, reviewKey)
}

// readAdminTarget reads the target's current state, or for tree creation the
// native tree catalog.
func readAdminTarget(ctx context.Context, client *gramps.Client, plan *AdminPlan, input AdminInput) error {
	if input.Kind != "tree" || input.Action != "create" {
		var err error
		plan.Before, err = endpoint.AdminRead(ctx, client, input.Kind, input.Target)
		plan.Method = "PUT"
		return err
	}
	resp, err := client.Get(ctx, "trees/", nil)
	if err != nil {
		return endpoint.AdminCapabilityError(err)
	}
	if jsoninput.Decode(resp.Body, &plan.Catalog) != nil {
		return errors.New("invalid native tree catalog")
	}
	slices.SortFunc(plan.Catalog, func(a, b resource.Object) int { return strings.Compare(a.Str("id"), b.Str("id")) })
	plan.Path, plan.Method = "trees/", "POST"
	return nil
}

func planAdminToggle(plan *AdminPlan, action string) error {
	if plan.Before == nil {
		return errors.New("tree enable/disable requires an existing tree")
	}
	var err error
	plan.After, err = resource.Clone(plan.Before)
	if err != nil {
		return err
	}
	plan.After["enabled"] = action == "enable"
	plan.Path += "/" + action
	plan.Method = "POST"
	plan.Changed = !reflect.DeepEqual(plan.Before, plan.After)
	return nil
}

// planAdminFields applies a create, edit or set patch to the target's state.
func planAdminFields(plan *AdminPlan, input AdminInput, reviewKey []byte) error {
	var err error
	plan.After, err = resource.Clone(plan.Before)
	if err != nil {
		return err
	}
	if plan.After == nil {
		plan.After = resource.Object{}
	}
	if input.Kind == "tree-config" {
		maps.Copy(plan.After, input.Patch)
		for _, key := range input.Remove {
			delete(plan.After, key)
		}
		plan.Payload = plan.After
	} else {
		for k, v := range input.Patch {
			plan.Payload[k] = v
			field := k
			if k == "name_new" {
				field = "name"
				plan.Readback = v.(string)
			}
			plan.After[field] = v
		}
		if input.Kind == "user" && input.Action == "create" {
			if err := planUserCreation(plan, input, reviewKey); err != nil {
				return err
			}
		}
	}
	plan.Changed = input.Action == "create" || !reflect.DeepEqual(plan.Before, plan.After)
	if len(input.Patch) == 0 && input.Kind != "tree-config" {
		return errors.New("provide administrative fields to change")
	}
	return nil
}

func planUserCreation(plan *AdminPlan, input AdminInput, reviewKey []byte) error {
	plan.Method = "POST"
	plan.After["name"] = input.Target
	// Retain only a private keyed commitment; the raw password is added
	// to the request after fresh-state and credential checks.
	var err error
	plan.passwordBinding, err = adminReviewMAC(reviewKey, "grmps-admin-password-v1", input.Password)
	if err != nil {
		return err
	}
	if _, ok := input.Patch["tree"]; !ok {
		tree := plan.Identity.Tree
		if tree == "" {
			plan.After["tree"] = nil
		} else {
			plan.After["tree"] = tree
		}
	}
	return nil
}

// validateAdminPatch checks only what the server would store changed or
// unusable (see the administration server gap); unknown, missing and
// mistyped fields are left to its 422.
func validateAdminPatch(input AdminInput) error {
	if _, ok := input.Patch["password"]; ok && input.Kind == "user" {
		return errors.New("passwords are read only from --password @FILE or @-, never from patch input")
	}
	for key, value := range input.Patch {
		var err error
		switch {
		case input.Kind == "user" && key == "role":
			// The server checks no range, and a role outside the permission
			// table fails every request that user makes.
			if n, ok := adminInteger(value); !ok || n < -2 || n > 5 {
				err = fmt.Errorf("%s must be a native role ID between -2 and 5", key)
			}
		case input.Kind == "tree" && (key == "min_role_ai" || strings.HasPrefix(key, "quota_")):
			if _, ok := adminInteger(value); !ok {
				err = fmt.Errorf("%s must be an exact integer", key)
			}
		case input.Kind == "user" && key == "name_new":
			// The server strips the new name; readback must find it unchanged.
			if text, ok := value.(string); !ok || text != strings.TrimSpace(text) {
				err = errors.New("new username must be a string without surrounding whitespace")
			}
		case input.Kind == "user" && key == "tree":
			if text, ok := value.(string); ok && strings.TrimSpace(text) == "" {
				err = fmt.Errorf("%s cannot be empty", key)
			}
		case input.Kind == "tree" && key == "name":
			err = validateTreeName(value, input.Action == "create")
		}
		if err != nil {
			return err
		}
	}
	if input.Kind == "tree" && input.Action == "create" {
		return validateTreeCreationDetails(input.Patch)
	}
	return nil
}

// validateTreeName refuses a name the server stores or reads back changed: it
// strips a rename (dbmanager.py:261) and reads the first line of the stored
// name stripped (dbmanager.py:114), and names a tree created with an empty
// name "unnamed tree" (dbmanager.py:76). An empty rename is the server's 422
// (dbmanager.py:262-263) and a non-string its schema's.
func validateTreeName(value any, create bool) error {
	text, ok := value.(string)
	if !ok {
		return nil
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		if create {
			return errors.New("name cannot be empty")
		}
		return nil
	}
	if text != trimmed || strings.ContainsAny(text, "\r\n") {
		return errors.New("tree name must have no surrounding whitespace or line breaks; the server stores it stripped")
	}
	return nil
}

// validateTreeCreationDetails refuses quotas and min_role_ai that tree
// creation would drop: it stores them only when quota_media or quota_people
// is nonzero (trees.py:175-181).
func validateTreeCreationDetails(patch resource.Object) error {
	details, stored := false, false
	for _, key := range []string{"quota_media", "quota_people", "min_role_ai"} {
		value, found := patch[key]
		if !found {
			continue
		}
		details = true
		if n, _ := adminInteger(value); key != "min_role_ai" && n != 0 {
			stored = true
		}
	}
	if details && !stored {
		return errors.New("native tree creation drops quotas and min_role_ai unless a quota is nonzero; set them with tree edit after creation")
	}
	return nil
}

// adminInteger reads an exact JSON integer; the server would cast a string
// and truncate a fraction.
func adminInteger(value any) (int64, bool) {
	number, ok := value.(json.Number)
	n, err := strconv.ParseInt(string(number), 10, 64)
	return n, ok && err == nil && strconv.FormatInt(n, 10) == string(number)
}

// treePermissions refuses a tree edit the token does not permit. The server
// renames a tree before it checks the quota and AI-role permissions
// (pinned gramps-web-api api/resources/trees.py:250-277), so a refused edit
// could leave a partial change. Other operations rely on the server's
// permission checks, which run before changing state.
func treePermissions(plan AdminPlan, input AdminInput) error {
	if input.Kind != "tree" || input.Action != "edit" {
		return nil
	}
	var operations []string
	for key := range input.Patch {
		if key == "quota_media" || key == "quota_people" {
			operations = append(operations, "tree_quota")
		}
		if key == "min_role_ai" {
			operations = append(operations, "tree_min_role_ai")
		}
	}
	for _, operation := range operations {
		if err := plan.Identity.Require(operation); err != nil {
			return err
		}
	}
	return nil
}

func (plan AdminPlan) ReviewHash() (string, error) {
	return adminReviewMAC(plan.reviewKey, "grmps-admin-review-v1", struct {
		Plan            AdminPlan
		PasswordBinding string
	}{plan, plan.passwordBinding})
}

// adminTarget names the administrative setting or account a write changes.
type adminTarget struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
}

// adminPreview is an administrative dry run: the target, the action and its state before and after, credentials hidden.
type adminPreview struct {
	write.PreviewHead
	adminTarget
	Action  string          `json:"action"`
	Changed bool            `json:"changed"`
	Before  resource.Object `json:"before"`
	After   resource.Object `json:"after"`
}

func (v adminPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(v.Action, v.Kind, v.Target)
	p.Fields(output.Field("Changes planned", v.Changed))
	p.Document(planmodel.RecordDiff{Changes: resource.Changes(adminTextValues(v.Before), adminTextValues(v.After))})
	v.RenderText(p)
	return p.Err()
}

func adminTextValues(record resource.Object) resource.Object {
	record = maps.Clone(record)
	for _, key := range []string{"role", "min_role_ai"} {
		if role := endpoint.RoleName(record.Str(key)); role != "" {
			record[key] = role
		}
	}
	return record
}

func (plan AdminPlan) Preview(hash string) output.Text {
	return adminPreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, adminTarget: adminTarget{plan.Kind, plan.Target}, Action: plan.Action, Changed: plan.Changed, Before: endpoint.AdminRedact(plan.Kind, plan.Target, plan.Before), After: endpoint.AdminRedact(plan.Kind, plan.Target, plan.After)}
}

// adminValue is an administrative write's target and its stored record, credentials hidden. A created user's password is never read back.
type adminValue struct {
	adminTarget
	Record           resource.Object `json:"record"`
	PasswordVerified *bool           `json:"password_verified,omitempty"`
}

func (r adminValue) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(r.Kind, r.Target)
	switch r.Kind {
	case "user":
		p.Fields(output.Field("Full name", r.Record.Str("full_name")), output.Field("Email", r.Record.Str("email")),
			output.Field("Role", endpoint.RoleName(r.Record.Str("role"))), output.Field("Tree", r.Record.Str("tree")))
		if r.PasswordVerified != nil {
			p.Fields(output.Field("Password verified", *r.PasswordVerified))
		}
	case "tree":
		p.Fields(output.Field("Name", r.Record.Str("name")), output.Field("Enabled", r.Record["enabled"]),
			output.Field("People quota", r.Record["quota_people"]), output.Field("Media quota", r.Record["quota_media"]),
			output.Field("Minimum AI role", endpoint.RoleName(r.Record.Str("min_role_ai"))))
	case "server-config":
		p.Fields(output.Field("Value", r.Record["value"]))
	}
	return p.Err()
}

func adminWrite(input AdminInput, reviewKey []byte) write.Reviewed[AdminPlan] {
	return write.Reviewed[AdminPlan]{
		Prepare: func(ctx context.Context, client *gramps.Client) (AdminPlan, error) {
			return prepareAdmin(ctx, client, input, reviewKey)
		},
		Stale: "administrative state or identity changed since review; no write sent",
		Dispatch: func(ctx context.Context, session *write.Session, plan AdminPlan) (write.Result, error) {
			return applyAdmin(ctx, session, plan, input)
		},
	}
}

// applyAdmin sends the reviewed administrative change, then reads the target
// back, since these writes return an empty body or an echo of their arguments
// (server gap: responses without stored state); the raw password of a new
// user is added only here.
func applyAdmin(ctx context.Context, session *write.Session, plan AdminPlan, input AdminInput) (write.Result, error) {
	client := session.Client()
	value := &adminValue{adminTarget: adminTarget{plan.Kind, plan.Target}, Record: endpoint.AdminRedact(plan.Kind, plan.Target, plan.After)}
	if !plan.Changed {
		return write.NoChange(value), nil
	}
	payload, err := resource.Clone(plan.Payload)
	if err != nil {
		return write.Result{}, err
	}
	if plan.Kind == "user" && plan.Action == "create" {
		payload["password"] = input.Password
	}
	body, err := resource.Encode(payload)
	if err != nil {
		return write.Result{}, err
	}
	request := gramps.Request{Method: plan.Method, Path: plan.Path}
	if plan.Method != "DELETE" {
		request.Body = body
	}
	status := map[string]planmodel.Status{"create": planmodel.Created, "delete": planmodel.Deleted}[plan.Action]
	if status == "" {
		status = planmodel.Updated
	}
	changes := resource.Changes(plan.Before, plan.After)
	for i, change := range changes {
		changes[i] = endpoint.AdminRedact("", "", change)
		if endpoint.SecretKey(change.Str("field")) || plan.Kind == "server-config" && endpoint.SecretKey(plan.Target) {
			changes[i]["from"], changes[i]["to"], changes[i]["redacted"] = "[redacted]", "[redacted]", true
		}
	}
	apply := &settingsApply{
		Requests: []gramps.Request{request},
		Explain:  func(err error) error { return explainAdminError(plan, err) },
		Affected: []planmodel.Record{{Type: plan.Kind, Handle: plan.Readback, Outcome: status}},
		Value:    value,
		Diff:     []planmodel.RecordDiff{{RecordRef: resource.RecordRef{Type: plan.Kind, Handle: plan.Readback}, Changes: changes}},
		Recovery: adminRecovery(plan),
		Details:  settingIntent{Kind: plan.Kind, Target: plan.Target, Intended: endpoint.AdminRedact(plan.Kind, plan.Target, plan.After)},
	}
	apply.Read = func(ctx context.Context, resp *gramps.Response) (any, error) {
		if plan.Kind == "tree" && plan.Action == "create" {
			var created resource.Object
			if jsoninput.Decode(resp.Body, &created) != nil || created.Str("id") == "" {
				return nil, errors.New("tree creation response omitted its ID; inspect tree list before retrying")
			}
			plan.Readback = created.Str("id")
			value.Target, apply.Diff[0].Handle = plan.Readback, plan.Readback
			apply.Affected[0].Handle, apply.Recovery = plan.Readback, adminRecovery(plan)
		}
		stored, err := endpoint.AdminRead(ctx, client, plan.Kind, plan.Readback)
		if err != nil {
			return nil, fmt.Errorf("administrative write sent but readback failed: %w", err)
		}
		value.Record = endpoint.AdminRedact(plan.Kind, plan.Target, stored)
		if plan.Kind == "user" && plan.Action == "create" {
			value.PasswordVerified = new(false)
		}
		if plan.Action == "delete" && stored != nil {
			return nil, errors.New("administration target still exists after deletion")
		}
		if (plan.Kind == "tree-config" || plan.Kind == "server-config") && !reflect.DeepEqual(stored, plan.After) {
			return nil, errors.New("native configuration readback differs from the complete intended state")
		}
		for key, want := range plan.After {
			// Tree usage can change independently; editable facts and unknown
			// configuration/user fields still receive exact readback checks.
			if plan.Kind == "tree" && !slices.Contains([]string{"name", "quota_people", "quota_media", "min_role_ai", "enabled"}, key) {
				continue
			}
			if !reflect.DeepEqual(stored[key], want) {
				return nil, fmt.Errorf("administrative readback differs at field %s", key)
			}
		}
		return nil, nil
	}
	return applySettings(ctx, session, apply)
}

func explainAdminError(plan AdminPlan, err error) error {
	var api *gramps.APIError
	if errors.As(err, &api) && plan.Kind == "server-config" && api.StatusCode == 404 {
		return fmt.Errorf("server setting is unavailable or unset; inspect server-settings list: %w", endpoint.CredentialRequestError(err))
	}
	if errors.As(err, &api) && plan.Kind == "user" {
		if api.StatusCode == 409 && plan.Action == "create" {
			return fmt.Errorf("user creation conflicts with an existing account or invalid fields; inspect users get and use users edit for an existing account: %w", endpoint.CredentialRequestError(err))
		}
		if api.StatusCode == 404 {
			return fmt.Errorf("user target or operation not found; inspect users list (users/- supports get and edit): %w", endpoint.CredentialRequestError(err))
		}
	}
	return endpoint.AdminCapabilityError(err)
}

func adminRecovery(plan AdminPlan) string {
	return "Inspect the native " + plan.Kind + " target " + plan.Readback + " before retrying; no administrative request is automatically retried."
}

const adminReviewKeySize = 32

// A private, persistent key prevents public review hashes from becoming
// offline guessing oracles for passwords or redacted native settings.
func loadAdminReviewKey(ctx context.Context, lockPath string) ([]byte, error) {
	if lockPath == "" {
		return nil, errors.New("administrative review requires a write lock path")
	}
	path := lockPath + ".admin-review-key"
	read := func() ([]byte, error) {
		file, err := fileinput.Open(ctx, path)
		if err != nil {
			return nil, err
		}
		defer func() { _ = file.Close() }()
		info, err := file.Stat()
		if err != nil {
			return nil, err
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("administrative review key must have owner-only permissions")
		}
		key, err := fileinput.ReadAll(ctx, file, adminReviewKeySize)
		if err != nil || len(key) != adminReviewKeySize {
			return nil, errors.New("cannot read a complete administrative review key")
		}
		return key, nil
	}
	key, err := read()
	if !errors.Is(err, os.ErrNotExist) {
		return key, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := atomicfile.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("create administrative review key directory: %w", err)
	}
	key = make([]byte, adminReviewKeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := atomicfile.Create(path, atomicfile.Bytes(key)); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("publish administrative review key: %w", err)
	}
	// Concurrent first uses must all read the exclusively published winner.
	return read()
}

func adminReviewMAC(key []byte, domain string, value any) (string, error) {
	if len(key) != adminReviewKeySize {
		return "", errors.New("administrative review is missing its private key")
	}
	body, err := resource.Encode(value)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(domain + "\x00"))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

type AdminOptions struct {
	Input  AdminInput
	Expect string
	DryRun bool
}

func Admin(ctx context.Context, runtime write.Runtime, options AdminOptions) (write.Result, error) {
	key, err := loadAdminReviewKey(ctx, runtime.LockPath)
	if err != nil {
		return write.Result{}, err
	}
	return adminWrite(options.Input, key).Run(ctx, runtime, write.Review{Expect: options.Expect, DryRun: options.DryRun, Required: true})
}
