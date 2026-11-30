package planmodel

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
)

// Validate checks task edits before any reference lookup.
func (input TaskInput) Validate() error {
	if _, err := input.Attributes(); err != nil {
		return fault.InvalidInput(err)
	}
	if input.Subjects != nil {
		for _, subject := range *input.Subjects {
			if _, _, err := resource.EvidenceSubject(resource.Notes, subject); err != nil {
				return fault.InvalidInput(err)
			}
		}
	}
	return nil
}

func (input TaskInput) Attributes() ([]resource.Object, error) {
	if input.Status == "" && input.Priority == "" && input.Title == nil && input.Text == nil && input.Subjects == nil {
		return nil, errors.New("set --title, --text, --subject/--clear-subjects, --status or --priority")
	}
	if input.Title != nil && strings.TrimSpace(*input.Title) == "" {
		return nil, errors.New("task title is empty")
	}
	if input.Text != nil && strings.TrimSpace(*input.Text) == "" {
		return nil, errors.New("task description is empty")
	}
	changes := []resource.Object{}
	if input.Status != "" {
		statuses := resource.TaskStatuses()
		i := slices.IndexFunc(statuses, func(s string) bool { return strings.EqualFold(s, input.Status) })
		if i < 0 {
			return nil, fmt.Errorf("status must be one of %s", strings.Join(statuses, ", "))
		}
		changes = append(changes, taskAttribute("Status", statuses[i]))
	}
	if input.Priority != "" {
		value, err := resource.TaskPriorityValue(input.Priority)
		if err != nil {
			return nil, err
		}
		changes = append(changes, taskAttribute("Priority", value))
	}
	return changes, nil
}

func taskAttribute(kind, value string) resource.Object {
	return resource.Object{"_class": "SrcAttribute", "private": false, "type": kind, "value": value}
}
