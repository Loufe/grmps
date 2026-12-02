package resource

import (
	"context"
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/graph"
	"github.com/Loufe/grmps/internal/output"
)

type GraphOptions struct {
	Direction              string
	Generations, MaxPeople int
}

func (o GraphOptions) Validate() error {
	if !slices.Contains([]string{"ancestors", "descendants", "relationships"}, o.Direction) {
		return fault.InvalidInput(fmt.Errorf("invalid graph direction"))
	}
	return nil
}

type familyEdge struct {
	from, to, role, family string
	relationship           any
	partner                bool
}

func familyEdges(family Object) []familyEdge {
	edges := []familyEdge{}
	for _, child := range List(family["child_ref_list"]) {
		for _, role := range []string{"father", "mother"} {
			parent := family.Str(role + "_handle")
			if parent == "" || child.Str("ref") == "" {
				continue
			}
			relationship := child["frel"]
			if role == "mother" {
				relationship = child["mrel"]
			}
			edges = append(edges, familyEdge{from: parent, to: child.Str("ref"), role: role, relationship: relationship, family: family.Str("handle")})
		}
	}
	if father, mother := family.Str("father_handle"), family.Str("mother_handle"); father != "" && mother != "" {
		edges = append(edges, familyEdge{from: father, to: mother, relationship: family["type"], family: family.Str("handle"), partner: true})
	}
	return edges
}

// Index both endpoints in family order, retaining each family's native edge
// order. Restrict each generation to its referenced families as before.
func familyAdjacency(families []Object, cache map[string][]familyEdge) map[string][]familyEdge {
	adjacency := map[string][]familyEdge{}
	for _, family := range families {
		handle := family.Str("handle")
		edges, ok := cache[handle]
		if !ok {
			edges = familyEdges(family)
			cache[handle] = edges
		}
		for _, edge := range edges {
			adjacency[edge.from] = append(adjacency[edge.from], edge)
			if edge.to != edge.from {
				adjacency[edge.to] = append(adjacency[edge.to], edge)
			}
		}
	}
	return adjacency
}

// PersonGraphView is the CLI-defined graph view: its root and bounds, the
// people read with their generation, the links between them, and the people
// beyond the bounds. Typed nodes and edges keep RelationshipPath correct on
// copied or decoded graphs. Handles sit beside the Gramps IDs that text output
// shows.
type PersonGraphView struct {
	Root        string      `json:"root_handle"`
	RootID      string      `json:"root_id"`
	Direction   string      `json:"direction"`
	Generations int         `json:"generations"`
	MaxPeople   int         `json:"max_people"`
	Nodes       []Object    `json:"nodes"`
	Edges       []GraphEdge `json:"edges"`
	Count       int         `json:"count"`
	Complete    bool        `json:"complete"`
	Boundary    []string    `json:"boundary_handles"`
}

// GraphEdge is one recorded parent/child or partner link, oriented from the
// person reached first. Relationship is the native child or family type; Role
// is father or mother, and null for partner edges.
type GraphEdge struct {
	From         string `json:"from_handle"`
	FromID       string `json:"from_id"`
	To           string `json:"to_handle"`
	ToID         string `json:"to_id"`
	Relation     string `json:"relation"`
	Relationship any    `json:"relationship"`
	Role         any    `json:"role"`
	Family       string `json:"family_handle"`
	FamilyID     string `json:"family_id"`
}

func personGraph(ctx context.Context, lookup *Lookup, root Object, o GraphOptions) (PersonGraphView, error) {
	first := PersonSummary(root)
	first["generation"] = 0
	walk := &graphWalk{
		options: o, nodes: []Object{first}, edges: []GraphEdge{}, boundary: []string{},
		seen: map[string]bool{root.Str("handle"): true}, edgeSeen: map[string]bool{}, familyCache: map[string][]familyEdge{},
		ids: map[string]string{root.Str("handle"): root.Str("gramps_id")},
	}
	frontier := []Object{root}
	for generation := 1; generation <= o.Generations && len(frontier) > 0; generation++ {
		var err error
		if frontier, err = walk.generation(ctx, lookup, frontier, generation); err != nil {
			return PersonGraphView{}, err
		}
		if generation == o.Generations {
			walk.markActiveBoundary(frontier)
		}
		if len(walk.nodes) >= o.MaxPeople && len(walk.boundary) > 0 {
			break
		}
	}
	return PersonGraphView{Root: root.Str("handle"), RootID: root.Str("gramps_id"), Direction: o.Direction, Nodes: walk.nodes, Edges: walk.edges, Count: len(walk.nodes), Generations: o.Generations, MaxPeople: o.MaxPeople, Complete: !walk.truncated, Boundary: walk.boundary}, nil
}

// graphWalk is a breadth-first person graph traversal bounded by generations
// and people.
type graphWalk struct {
	options     GraphOptions
	nodes       []Object
	edges       []GraphEdge
	boundary    []string
	truncated   bool
	seen        map[string]bool
	edgeSeen    map[string]bool
	familyCache map[string][]familyEdge
	// ids holds the Gramps ID of each person and family read, by handle.
	ids map[string]string
}

type plannedGraphEdge struct {
	edge GraphEdge
	key  string
}

// generation reads the next generation's people from the frontier's families
// and returns them as the next frontier.
func (w *graphWalk) generation(ctx context.Context, lookup *Lookup, frontier []Object, generation int) ([]Object, error) {
	familyHandles := []string{}
	for _, person := range frontier {
		if w.options.Direction != "descendants" {
			familyHandles = append(familyHandles, HandleValues(person, "parent_family_list")...)
		}
		if w.options.Direction != "ancestors" {
			familyHandles = append(familyHandles, HandleValues(person, "family_list")...)
		}
	}
	families, err := lookup.BorrowRecords(ctx, Families, familyHandles)
	if err != nil {
		return nil, err
	}
	for _, family := range families {
		w.ids[family.Str("handle")] = family.Str("gramps_id")
	}
	planned, candidates := w.planEdges(frontier, familyAdjacency(families, w.familyCache))
	if remaining := w.options.MaxPeople - len(w.nodes); len(candidates) > remaining {
		w.boundary = append(w.boundary, candidates[remaining:]...)
		candidates = candidates[:remaining]
		w.truncated = true
	}
	people, err := lookup.BorrowRecords(ctx, People, candidates)
	if err != nil {
		return nil, err
	}
	for _, person := range people {
		value := PersonSummary(person)
		value["generation"] = generation
		w.nodes = append(w.nodes, value)
		w.seen[person.Str("handle")] = true
		w.ids[person.Str("handle")] = person.Str("gramps_id")
	}
	for _, item := range planned {
		if w.seen[item.edge.To] && !w.edgeSeen[item.key] {
			edge := item.edge
			edge.FromID, edge.ToID, edge.FamilyID = w.ids[edge.From], w.ids[edge.To], w.ids[edge.Family]
			w.edges = append(w.edges, edge)
			w.edgeSeen[item.key] = true
		}
	}
	return people, nil
}

// planEdges orients the frontier's family edges and returns them with the
// unseen people they reach.
func (w *graphWalk) planEdges(frontier []Object, adjacency map[string][]familyEdge) ([]plannedGraphEdge, []string) {
	planned := []plannedGraphEdge{}
	candidates := []string{}
	candidateSeen := map[string]bool{}
	for _, person := range frontier {
		handle := person.Str("handle")
		for _, edge := range adjacency[handle] {
			to, relation, ok := graph.Orient(handle, edge.from, edge.to, w.options.Direction, edge.partner)
			if !ok {
				continue
			}
			key := handle + "/" + to + "/" + edge.family + "/" + edge.role
			var role any = edge.role
			if edge.partner {
				role = nil
			}
			planned = append(planned, plannedGraphEdge{GraphEdge{From: handle, To: to, Relation: relation, Relationship: edge.relationship, Role: role, Family: edge.family}, key})
			if !w.seen[to] && !candidateSeen[to] {
				candidates = append(candidates, to)
				candidateSeen[to] = true
			}
		}
	}
	return planned, candidates
}

// markActiveBoundary records last-generation people whose families continue
// in the traversal direction.
func (w *graphWalk) markActiveBoundary(frontier []Object) {
	for _, person := range frontier {
		active := len(HandleValues(person, "parent_family_list")) > 0
		if w.options.Direction == "descendants" {
			active = len(HandleValues(person, "family_list")) > 0
		}
		if w.options.Direction == "relationships" {
			active = active || len(HandleValues(person, "family_list")) > 0
		}
		if active {
			w.boundary = append(w.boundary, person.Str("handle"))
			w.truncated = true
		}
	}
}

// RelationshipPath returns a shortest recorded chain. It labels native parent,
// child and partner steps rather than inferring ambiguous kinship terminology.
// Breadth-first search retains the first predecessor in native edge order and
// reconstructs only the selected path after reaching its target.
func RelationshipPath(value PersonGraphView, target string) ([]GraphStep, bool) {
	nodes := map[string]Object{}
	for _, node := range value.Nodes {
		nodes[node.Str("handle")] = node
	}
	adjacency := map[string][]GraphEdge{}
	for _, edge := range value.Edges {
		adjacency[edge.From] = append(adjacency[edge.From], edge)
	}
	start := value.Root
	visited := map[string]bool{start: true}
	predecessor := map[string]GraphEdge{}
	queue := []string{start}
	for head := 0; head < len(queue); head++ {
		current := queue[head]
		if current == target {
			chain := []GraphEdge{}
			for current != start {
				edge := predecessor[current]
				chain = append(chain, edge)
				current = edge.From
			}
			path := make([]GraphStep, len(chain)+1)
			path[0] = GraphStep{Person: nodes[start]}
			for i, edge := range chain {
				path[len(chain)-i] = GraphStep{Person: nodes[edge.To], GraphLink: &GraphLink{Relation: edge.Relation, Relationship: edge.Relationship, FamilyHandle: edge.Family, FamilyID: edge.FamilyID, Role: edge.Role}}
			}
			return path, true
		}
		for _, edge := range adjacency[current] {
			next := edge.To
			if visited[next] {
				continue
			}
			visited[next] = true
			predecessor[next] = edge
			queue = append(queue, next)
		}
	}
	return []GraphStep{}, false
}

// GraphStep is one person on a relationship path and, after the first, the recorded link that reaches them.
type GraphStep struct {
	Person Object `json:"person"`
	*GraphLink
}

// GraphLink is the recorded link a path step follows: the relation, the native relationship type, the family and the parent's role.
type GraphLink struct {
	Relation     string `json:"relation"`
	Relationship any    `json:"relationship"`
	FamilyHandle string `json:"family_handle"`
	FamilyID     string `json:"family_id"`
	Role         any    `json:"role"`
}

// RelationshipView is the shortest recorded chain between two people within the graph read from the first: the first person's node, then one step per link, each naming the person it reaches.
type RelationshipView struct {
	First       Object      `json:"first"`
	Second      Object      `json:"second"`
	Found       bool        `json:"found"`
	Path        []GraphStep `json:"path"`
	Complete    bool        `json:"complete"`
	Boundary    []string    `json:"boundary"`
	Generations int         `json:"generations"`
	MaxPeople   int         `json:"max_people"`
}

func ReadPersonGraph(ctx context.Context, lookup *Lookup, ref, second string, options GraphOptions) (output.Text, error) {
	if err := options.Validate(); err != nil {
		return nil, err
	}
	person, err := lookup.Find(ctx, People, ref)
	if err != nil {
		return nil, err
	}
	var target Object
	if second != "" {
		target, err = lookup.Find(ctx, People, second)
		if err != nil {
			return nil, err
		}
	}
	graph, err := personGraph(ctx, lookup, person, options)
	if err != nil {
		return nil, err
	}
	if second != "" {
		path, found := RelationshipPath(graph, target.Str("handle"))
		return RelationshipView{First: PersonSummary(person), Second: PersonSummary(target), Found: found, Path: path, Complete: graph.Complete, Boundary: graph.Boundary, Generations: options.Generations, MaxPeople: options.MaxPeople}, nil
	}
	return graph, nil
}
