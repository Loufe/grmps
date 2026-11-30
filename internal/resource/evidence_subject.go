package resource

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
)

func CitationSubject(ref string) (Type, string, string, error) {
	t, id, path, err := ParseSubject(ref)
	if err != nil {
		return Type{}, "", "", err
	}
	if path == "" {
		path = "citation_list"
	}
	parts := strings.Split(path, ".")
	if target, ok := HandleListTarget(parts[len(parts)-1]); !ok || target != Citations {
		return Type{}, "", "", fault.InvalidInput(errors.New("citation attachment path must end in citation_list"))
	}
	if _, err := WritablePath(t, path); err != nil {
		return Type{}, "", "", err
	}
	return t, id, path, nil
}

func EvidenceSubject(kind Type, subject string) (Type, string, error) {
	if kind == Citations {
		target, ref, _, err := CitationSubject(subject)
		return target, ref, err
	}
	target, ref, err := ParseTarget(subject)
	if err != nil {
		return Type{}, "", fmt.Errorf("note subject: %w", err)
	}
	if _, err := WritablePath(target, "note_list"); err != nil {
		return Type{}, "", fmt.Errorf("a %s cannot hold notes", target.Singular)
	}
	return target, ref, nil
}
