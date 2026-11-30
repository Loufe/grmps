package resource

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
)

func wideGraphFixture(t testing.TB, width int, cycle bool) (*Lookup, Object) {
	t.Helper()
	lookup := NewLookup(nil)
	root := Object{"handle": "root", "primary_name": map[string]any{"first_name": "Root"}, "family_list": []any{"wide"}}
	children := []any{}
	remember := func(kind Type, record Object) {
		if err := lookup.Remember(kind, record); err != nil {
			t.Fatal(err)
		}
	}
	for i := range width {
		p, q, f := fmt.Sprintf("p%04d", i), fmt.Sprintf("q%04d", i), fmt.Sprintf("f%04d", i)
		children = append(children, map[string]any{"ref": p, "frel": "Birth", "mrel": "Adopted"})
		remember(People, Object{"handle": p, "parent_family_list": []any{"wide"}, "family_list": []any{f}})
		grandchild := Object{"handle": q, "parent_family_list": []any{f}}
		if cycle {
			grandchild["family_list"] = []any{"cycle"}
		}
		remember(People, grandchild)
		remember(Families, Object{"handle": f, "father_handle": p, "child_ref_list": []any{map[string]any{"ref": q, "frel": "Birth"}}})
	}
	remember(Families, Object{"handle": "wide", "father_handle": "root", "child_ref_list": children})
	if cycle {
		root["parent_family_list"] = []any{"cycle"}
		remember(Families, Object{"handle": "cycle", "type": "Married", "father_handle": "q0000", "mother_handle": "q0001", "child_ref_list": []any{map[string]any{"ref": "root", "frel": "Adopted", "mrel": "Birth"}}})
	}
	remember(People, root)
	return lookup, root
}
func TestPersonGraphOrderingCyclesAndBounds(t *testing.T) {
	// The two branches converge on root through the cycle family. Explicit
	// expectations pin native family/child order and omit edges to capped nodes.
	edge := func(from, to, relation, family, relationship string, role any) GraphEdge {
		return GraphEdge{From: from, To: to, Relation: relation, Family: family, Relationship: relationship, Role: role}
	}
	descendants := []GraphEdge{
		edge("root", "p0000", "child", "wide", "Birth", "father"),
		edge("root", "p0001", "child", "wide", "Birth", "father"),
		edge("p0000", "q0000", "child", "f0000", "Birth", "father"),
		edge("p0001", "q0001", "child", "f0001", "Birth", "father"),
	}
	cycle := append(slices.Clone(descendants),
		edge("q0000", "root", "child", "cycle", "Adopted", "father"),
		edge("q0001", "root", "child", "cycle", "Birth", "mother"))
	ancestors := []GraphEdge{
		edge("root", "q0000", "parent", "cycle", "Adopted", "father"),
		edge("root", "q0001", "parent", "cycle", "Birth", "mother"),
		edge("q0000", "p0000", "parent", "f0000", "Birth", "father"),
		edge("q0001", "p0001", "parent", "f0001", "Birth", "father"),
		edge("p0000", "root", "parent", "wide", "Birth", "father"),
		edge("p0001", "root", "parent", "wide", "Birth", "father"),
	}
	relationships := []GraphEdge{
		edge("root", "q0000", "parent", "cycle", "Adopted", "father"),
		edge("root", "q0001", "parent", "cycle", "Birth", "mother"),
		edge("root", "p0000", "child", "wide", "Birth", "father"),
		edge("root", "p0001", "child", "wide", "Birth", "father"),
		edge("q0000", "p0000", "parent", "f0000", "Birth", "father"),
		edge("q0000", "root", "child", "cycle", "Adopted", "father"),
		edge("q0000", "q0001", "partner", "cycle", "Married", nil),
		edge("q0001", "root", "child", "cycle", "Birth", "mother"),
		edge("q0001", "q0000", "partner", "cycle", "Married", nil),
		edge("q0001", "p0001", "parent", "f0001", "Birth", "father"),
		edge("p0000", "q0000", "child", "f0000", "Birth", "father"),
		edge("p0000", "root", "parent", "wide", "Birth", "father"),
		edge("p0001", "q0001", "child", "f0001", "Birth", "father"),
		edge("p0001", "root", "parent", "wide", "Birth", "father"),
	}
	for _, tc := range []struct {
		name, direction    string
		cycle              bool
		generations, limit int
		nodes, boundary    string
		edges              []GraphEdge
	}{
		{"descendants", "descendants", false, 6, 100, "root:0,p0000:1,p0001:1,q0000:2,q0001:2", "", descendants},
		{"cycle", "descendants", true, 6, 100, "root:0,p0000:1,p0001:1,q0000:2,q0001:2", "", cycle},
		{"root limit", "descendants", false, 6, 1, "root:0", "p0000,p0001", []GraphEdge{}},
		{"partial generation", "descendants", false, 6, 4, "root:0,p0000:1,p0001:1,q0000:2", "q0001", descendants[:3]},
		{"generation limit", "descendants", false, 1, 100, "root:0,p0000:1,p0001:1", "p0000,p0001", descendants[:2]},
		{"cycle boundary", "descendants", true, 2, 100, "root:0,p0000:1,p0001:1,q0000:2,q0001:2", "q0000,q0001", descendants},
		{"no ancestors", "ancestors", false, 6, 100, "root:0", "", []GraphEdge{}},
		{"ancestors", "ancestors", true, 6, 100, "root:0,q0000:1,q0001:1,p0000:2,p0001:2", "", ancestors},
		{"relationships", "relationships", true, 6, 100, "root:0,q0000:1,q0001:1,p0000:1,p0001:1", "", relationships},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup, root := wideGraphFixture(t, 2, tc.cycle)
			got, err := personGraph(context.Background(), lookup, root, GraphOptions{Direction: tc.direction, Generations: tc.generations, MaxPeople: tc.limit})
			if err != nil {
				t.Fatal(err)
			}
			nodes := []string{}
			for _, node := range got.Nodes {
				nodes = append(nodes, fmt.Sprintf("%s:%v", node.Str("handle"), node["generation"]))
			}
			if strings.Join(nodes, ",") != tc.nodes || !reflect.DeepEqual(got.Edges, tc.edges) || strings.Join(got.Boundary, ",") != tc.boundary {
				t.Fatalf("nodes=%v\nedges=%v\nboundary=%v\nwant nodes=%s\nedges=%v\nboundary=%s", nodes, got.Edges, got.Boundary, tc.nodes, tc.edges, tc.boundary)
			}
			if got.Root != "root" || got.Direction != tc.direction || got.Generations != tc.generations || got.MaxPeople != tc.limit || got.Count != len(got.Nodes) || got.Complete != (tc.boundary == "") {
				t.Fatalf("incorrect graph metadata: %+v", got)
			}
		})
	}
}

func BenchmarkPersonGraph(b *testing.B) {
	for _, cycle := range []bool{false, true} {
		lookup, root := wideGraphFixture(b, 180, cycle)
		options := GraphOptions{Direction: "relationships", Generations: 6, MaxPeople: 10000}
		b.Run(fmt.Sprintf("cycle=%v", cycle), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := personGraph(context.Background(), lookup, root, options); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestRelationshipPathPreservesShortestTiesCyclesAndMissingTargets(t *testing.T) {
	value := PersonGraphView{Root: "root", Nodes: []Object{{"handle": "root"}, {"handle": "a"}, {"handle": "b"}, {"handle": "end"}}, Edges: []GraphEdge{
		{From: "root", To: "root", Family: "self"},
		{From: "root", To: "b", Relation: "child", Relationship: "Adopted", Family: "first", Role: "father"},
		{From: "root", To: "a", Family: "second"},
		{From: "b", To: "root", Family: "cycle"},
		{From: "a", To: "end", Family: "second"},
		{From: "b", To: "end", Family: "first"},
	}}
	root := GraphStep{Person: value.Nodes[0]}
	first := GraphStep{Person: value.Nodes[2], GraphLink: &GraphLink{Relation: "child", Relationship: "Adopted", FamilyHandle: "first", Role: "father"}}
	for _, tc := range []struct {
		target string
		want   []GraphStep
	}{
		{"root", []GraphStep{root}},
		{"a", []GraphStep{root, {Person: value.Nodes[1], GraphLink: &GraphLink{FamilyHandle: "second"}}}},
		{"b", []GraphStep{root, first}},
		{"end", []GraphStep{root, first, {Person: value.Nodes[3], GraphLink: &GraphLink{FamilyHandle: "first"}}}},
		{"missing", []GraphStep{}},
	} {
		got, found := RelationshipPath(value, tc.target)
		if found != (len(tc.want) > 0) || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("path for %s: got %v (found=%v), want %v", tc.target, got, found, tc.want)
		}
	}
}
func TestRelationshipPathWorksOnDecodedGraphs(t *testing.T) {
	lookup, root := wideGraphFixture(t, 3, true)
	graph, err := personGraph(context.Background(), lookup, root, GraphOptions{Direction: "relationships", Generations: 3, MaxPeople: 100})
	if err != nil {
		t.Fatal(err)
	}
	body, err := Encode(graph)
	if err != nil {
		t.Fatal(err)
	}
	var decoded PersonGraphView
	if err := jsoninput.Decode(body, &decoded); err != nil {
		t.Fatal(err)
	}
	want, found := RelationshipPath(graph, "q0002")
	got, decodedFound := RelationshipPath(decoded, "q0002")
	wantJSON, _ := Encode(want)
	gotJSON, _ := Encode(got)
	if !found || !decodedFound || len(got) != 3 || string(gotJSON) != string(wantJSON) {
		t.Fatalf("decoded graph path differs: %s, want %s", gotJSON, wantJSON)
	}
}

func pathFixture(size int) PersonGraphView {
	nodes, edges := []Object{}, []GraphEdge{}
	for i := range size {
		current := fmt.Sprint(i)
		nodes = append(nodes, Object{"handle": current})
		if i > 0 {
			edges = append(edges, GraphEdge{From: fmt.Sprint(i - 1), To: current, Relation: "child", Family: "recorded"})
		}
		if i > 1 {
			edges = append(edges, GraphEdge{From: current, To: "0", Relation: "cycle"})
		}
	}
	return PersonGraphView{Root: "0", Nodes: nodes, Edges: edges}
}
func BenchmarkRelationshipPath(b *testing.B) {
	value := pathFixture(1200)
	for _, target := range []string{"1199", "missing"} {
		b.Run("target="+target, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				RelationshipPath(value, target)
			}
		})
	}
}
