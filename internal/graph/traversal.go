// Package graph contains identity-independent relationship traversal rules.
package graph

// Orient selects and orients a recorded parent-child or partner edge for one
// vertex, returning the other endpoint and its relation. Both local collections
// and batched live reads use these rules; data loading, evidence closure and
// completeness reporting belong to their callers.
func Orient(person, from, to, direction string, partner bool) (other, relation string, ok bool) {
	relation = "child"
	if partner {
		if direction != "relationships" && direction != "spouses" {
			return "", "", false
		}
		relation = "partner"
	} else if direction == "spouses" {
		return "", "", false
	}
	if from == person && direction != "ancestors" {
		return to, relation, true
	}
	if to == person && direction != "descendants" {
		if !partner {
			relation = "parent"
		}
		return from, relation, true
	}
	return "", "", false
}
