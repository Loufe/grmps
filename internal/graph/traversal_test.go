package graph

import "testing"

func TestOrient(t *testing.T) {
	for _, test := range []struct {
		person, from, to, direction string
		partner                     bool
		other, relation             string
		ok                          bool
	}{
		{"p", "p", "c", "descendants", false, "c", "child", true},
		{"p", "p", "c", "relationships", false, "c", "child", true},
		{"p", "p", "c", "ancestors", false, "", "", false},
		{"c", "p", "c", "ancestors", false, "p", "parent", true},
		{"c", "p", "c", "relationships", false, "p", "parent", true},
		{"c", "p", "c", "descendants", false, "", "", false},
		{"p", "p", "c", "spouses", false, "", "", false},
		{"a", "a", "b", "spouses", true, "b", "partner", true},
		{"b", "a", "b", "relationships", true, "a", "partner", true},
		{"a", "a", "b", "descendants", true, "", "", false},
		{"x", "a", "b", "relationships", false, "", "", false},
	} {
		other, relation, ok := Orient(test.person, test.from, test.to, test.direction, test.partner)
		if other != test.other || relation != test.relation || ok != test.ok {
			t.Errorf("Orient(%q, %q, %q, %q, %t) = %q, %q, %t", test.person, test.from, test.to, test.direction, test.partner, other, relation, ok)
		}
	}
}
