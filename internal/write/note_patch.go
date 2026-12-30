package write

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

type NotePatch struct {
	Ref, Mode, Anchor, Text string
	Review
}

func (runtime Runtime) PatchNote(ctx context.Context, patch NotePatch) (MutationResult, error) {
	if patch.Ref == "" || patch.Mode != "append" && patch.Anchor == "" {
		return MutationResult{}, fault.InvalidInput(errors.New("supply a note and a nonempty anchor or --append"))
	}
	if !utf8.ValidString(patch.Text) || !utf8.ValidString(patch.Anchor) {
		return MutationResult{}, fault.InvalidInput(errors.New("note patch must be valid UTF-8"))
	}
	return runtime.ApplyReviewedMutation(ctx, patch.Review, "note or tree changed since review", func(ctx context.Context, client *gramps.Client) (MutationPlan, string, error) {
		options := MutationInput{Kind: resource.Notes, Ref: patch.Ref}
		plan, err := PlanPrepared(ctx, resource.NewLookup(client), options, patch.apply)
		if err != nil {
			return plan, "", err
		}
		if !patch.DryRun && patch.Expect == "" {
			return plan, "", nil
		}
		hash, err := MutationReviewHash(ctx, client, plan)
		return plan, hash, err
	})
}

func (p NotePatch) apply(_ context.Context, _ *resource.Lookup, note resource.Object) (resource.Object, error) {
	text := note.Obj("text")
	source := text.Str("string")
	left, right := len(source), len(source)
	if p.Mode != "append" {
		left = strings.Index(source, p.Anchor)
		if left < 0 || left != strings.LastIndex(source, p.Anchor) {
			return nil, fault.StaleReview(errors.New("note anchor must occur exactly once"))
		}
		right = left + len(p.Anchor)
		switch p.Mode {
		case "before":
			right = left
		case "after":
			left = right
		case "replace":
		default:
			return nil, fault.InvalidInput(errors.New("unknown note patch mode"))
		}
	}
	if source[left:right] == p.Text {
		return note, nil
	}
	content := source[:left] + p.Text + source[right:]
	if strings.TrimSpace(content) == "" {
		return nil, fault.InvalidInput(errors.New("patch would empty the note"))
	}
	start := utf8.RuneCountInString(source[:left])
	end := start + utf8.RuneCountInString(source[left:right])
	delta := utf8.RuneCountInString(p.Text) - (end - start)
	err := resource.ReflowStyledText(text, content, func(offset int, isEnd bool) (int, error) {
		switch {
		case offset < start || offset == start && (isEnd || start != end):
			return offset, nil
		case offset >= end:
			return offset + delta, nil
		default:
			return 0, fault.InvalidInput(fmt.Errorf("style boundary at %d falls inside the replacement", offset))
		}
	})
	return note, err
}
