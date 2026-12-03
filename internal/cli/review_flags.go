package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

// confirmation is a write command's --expect policy.
type confirmation struct {
	expect   bool   // declares --expect for the --dry-run review_hash
	required bool   // refuses writes without --expect
	with     string // flag that makes --expect required, when not always
}

var (
	// previewOnly declares --dry-run for a write whose preview has no review_hash.
	previewOnly = confirmation{}
	// expectOptional checks a supplied review_hash; writes may proceed without one.
	expectOptional = confirmation{expect: true}
	// expectRequired refuses writes without the review_hash from --dry-run.
	expectRequired = confirmation{expect: true, required: true}
)

// expectRequiredWith requires --expect only for writes that set flag.
func expectRequiredWith(flag string) confirmation {
	return confirmation{expect: true, required: true, with: flag}
}

// confirmationAnnotation records a required --expect policy for writeRuntime.
const confirmationAnnotation = "grmps-confirmation"

// attachReviewFlags declares --dry-run and, by policy, --expect, and states
// the policy in the --expect help. A required confirmation is checked when the
// command sets up its write runtime, after its local validation and before
// any request.
func attachReviewFlags(cmd *cobra.Command, policy confirmation, dryRun *bool, expect *string, preview string) {
	cmd.Flags().BoolVar(dryRun, "dry-run", false, preview)
	if !policy.expect {
		return
	}
	usage := "Confirm with the review_hash from --dry-run"
	switch {
	case policy.with != "":
		usage += " (required with --" + policy.with + ")"
	case policy.required:
		usage += " (required to write)"
	default:
		usage += " (optional; refuses a changed review)"
	}
	*expect = ""
	cmd.Flags().Var(reviewHash{expect}, "expect", usage)
	if policy.required {
		if cmd.Annotations == nil {
			cmd.Annotations = map[string]string{}
		}
		cmd.Annotations[confirmationAnnotation] = "--" + policy.with
	}
}

// checkConfirmation refuses an unconfirmed write that its policy requires,
// and under OrdinaryWrites any write that requires confirmation, previewed or not.
func checkConfirmation(cmd *cobra.Command, scope Scope) error {
	with, required := cmd.Annotations[confirmationAnnotation]
	if !required {
		return nil
	}
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	expect, _ := cmd.Flags().GetString("expect")
	review := write.Review{Expect: expect, DryRun: dryRun, Required: true}
	if with != "--" {
		review.Required, review.RequiredBy = cmd.Flags().Changed(strings.TrimPrefix(with, "--")), with
	}
	if review.Required && scope.Writes == OrdinaryWrites {
		if scope.Remote {
			return fault.InvalidInput(fmt.Errorf("%s needs review. Use gramps_reviewed_write to preview, then confirm with the tool's expect field", cmd.CommandPath()))
		}
		return fault.InvalidInput(errors.New(cmd.CommandPath() + " needs review: its preview's review_hash must be confirmed with --expect in a run that allows reviewed writes; nothing was sent"))
	}
	return review.Validate()
}

// toolReview holds a preview or confirmation given through the MCP tool's
// fields. The CLI parser still decides which command words are flag values.
type toolReview struct {
	preview bool
	expect  string
}

func (s Scope) applyToolReview(cmd *cobra.Command) error {
	if s.review == nil {
		return nil
	}
	flags := cmd.Flags()
	if s.Writes == AllWrites && flags.Changed("expect") {
		return fault.InvalidInput(errors.New("put the review hash in the tool's expect field"))
	}
	dryRun, _ := flags.GetBool("dry-run")
	if flags.Changed("dry-run") && dryRun != s.review.preview {
		return fault.InvalidInput(errors.New("remove the conflicting --dry-run argument to use the tool's preview or approval"))
	}
	name, value := "expect", s.review.expect
	if s.review.preview {
		name, value = "dry-run", "true"
	}
	if flags.Lookup(name) == nil {
		return fault.InvalidInput(fmt.Errorf("this MCP call requires a command that supports --%s", name))
	}
	if err := flags.Set(name, value); err != nil {
		return fault.InvalidInput(err)
	}
	return nil
}
