package importplan

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Loufe/grmps/internal/identity"
)

var coverageToken = regexp.MustCompile(`[[:alnum:]_:-]+`)
var sourcePerson = regexp.MustCompile(`^person:[0-9]+$`)
var bareNumber = regexp.MustCompile(`^[0-9]+$`)

func coverageKey(token, scope string) (string, error) {
	if sourcePerson.MatchString(token) {
		return token, nil
	}
	if scope != "" && bareNumber.MatchString(token) {
		token += ":" + scope
	}
	id, err := identity.ParseExternalIdentity("ancestry", token)
	return id.ID, err
}

func coverageList(ids []string, scope string) (map[string]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	keys := map[string]bool{}
	for _, text := range ids {
		k, err := coverageKey(strings.TrimSpace(text), scope)
		if err != nil {
			return nil, err
		}
		keys[k] = true
	}
	return keys, nil
}

func NewCoverageLists(scope string, queued, excluded []string) (CoverageLists, error) {
	if scope != "" {
		if _, err := identity.ParseExternalIdentity("ancestry", "1:"+scope); err != nil {
			return CoverageLists{}, fmt.Errorf("invalid --ancestry-scope %q: %w", scope, err)
		}
	}
	q, err := coverageList(queued, scope)
	if err != nil {
		return CoverageLists{}, err
	}
	e, err := coverageList(excluded, scope)
	return CoverageLists{Queued: q, Excluded: e, NoteKeys: map[string]int{}}, err
}

func (lists CoverageLists) AddNote(ref, note, scope string) {
	seen := map[string]bool{}
	for _, token := range coverageToken.FindAllString(note, -1) {
		token = strings.Trim(token, ":")
		if bareNumber.MatchString(token) && len(token) < 10 {
			continue
		}
		if k, err := coverageKey(token, scope); err == nil {
			lists.Queued[k] = true
			seen[k] = true
		}
	}
	lists.NoteKeys[ref] = len(seen)
}
