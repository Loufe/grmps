package research

import (
	"context"

	"github.com/Loufe/grmps/internal/resource"
)

// Hierarchy is the places around a root place: the places read, the parent links between them with each reference's historical date, the unread boundary the depth and place bounds cut, and the other parents of enclosed places, which no bound would read.
type Hierarchy struct {
	Root         string            `json:"root"`
	Nodes        []resource.Object `json:"nodes"`
	Links        []HierarchyLink   `json:"links"`
	Count        int               `json:"count"`
	Complete     bool              `json:"complete"`
	Boundary     []string          `json:"boundary"`
	OtherParents []string          `json:"other_parents"`
	Depth        int               `json:"depth"`
	MaxPlaces    int               `json:"max_places"`
}

// HierarchyLink is a place's native reference to its enclosing place.
type HierarchyLink struct {
	Child     string          `json:"child"`
	Parent    string          `json:"parent"`
	Reference resource.Object `json:"reference"`
}

// PlaceHierarchy retains every parent reference and its historical date while
// bounding parent/child exploration. Revisited nodes are cycles/shared paths,
// and unread boundary nodes never imply a complete hierarchy.
func (l *Reader) PlaceHierarchy(ctx context.Context, root string) (Hierarchy, error) {
	walks, err := l.walkPlaceHierarchies(ctx, []string{root}, l.ByHandle)
	if err != nil {
		return Hierarchy{}, err
	}
	walk := walks[0]
	nodes, links := []resource.Object{}, []HierarchyLink{}
	for _, place := range walk.places {
		nodes = append(nodes, researchSummary(resource.Places, place))
		parents, _, err := place.ObjectsField("placeref_list")
		if err != nil {
			return Hierarchy{}, err
		}
		for _, parent := range parents {
			links = append(links, HierarchyLink{Child: place.Str("handle"), Parent: parent.Str("ref"), Reference: parent})
		}
	}
	// An enclosed place's other parents are never walked at any depth, so
	// they are listed apart from the boundary and leave the hierarchy
	// complete: every link names a place read or listed in one of the two.
	listed, others := map[string]bool{}, []string{}
	for _, handle := range walk.boundary {
		listed[handle] = true
	}
	for _, place := range walk.places {
		listed[place.Str("handle")] = true
	}
	for _, link := range links {
		if !listed[link.Parent] {
			listed[link.Parent] = true
			others = append(others, link.Parent)
		}
	}
	return Hierarchy{Root: root, Nodes: nodes, Links: links, Count: len(nodes), Complete: len(walk.boundary) == 0, Boundary: walk.boundary, OtherParents: others, Depth: l.view.HierarchyDepth, MaxPlaces: l.view.LinkedLimit}, nil
}

// placeNode is a place to read and the directions to follow from it: the root
// both ways, a place reached upward only its parents and one reached downward
// only the places it encloses, so siblings and cousins stay out.
type placeNode struct {
	handle    string
	depth     int
	direction placeDirection
}

// placeDirection is the way a hierarchy walk follows a place's links.
type placeDirection int

const (
	upward placeDirection = 1 << iota
	downward
	bothWays = upward | downward
)

// placeWalk is one root's breadth-first walk: its queue, visited set, the
// places it read in order and the unread boundary handles.
type placeWalk struct {
	queue    []placeNode
	seen     map[string]bool
	places   []resource.Object
	boundary []string
}

// walkPlaceHierarchies walks each root's ancestors and enclosed places. Every walk
// keeps its own order, visited set and place bound; each breadth-first level
// reads the eligible places and backlinks of all walks in shared batches.
// read returns the places kept in the walks: borrowed records when the walk
// only warms the cache, owned copies when they are rendered.
func (l *Reader) walkPlaceHierarchies(ctx context.Context, roots []string, read func(context.Context, resource.Type, string) (resource.Object, error)) ([]placeWalk, error) {
	walks := make([]placeWalk, len(roots))
	for i, root := range roots {
		walks[i] = placeWalk{queue: []placeNode{{handle: root, direction: bothWays}}, seen: map[string]bool{}, boundary: []string{}}
	}
	for {
		selected := make([][]placeNode, len(walks))
		batch := []placeNode{}
		for i := range walks {
			selected[i] = walks[i].nextLevel(l.view)
			batch = append(batch, selected[i]...)
		}
		if len(batch) == 0 {
			return walks, nil
		}
		if err := l.warmPlaceLevel(ctx, batch); err != nil {
			return nil, err
		}
		for i, items := range selected {
			for _, item := range items {
				if err := l.visitPlace(ctx, &walks[i], item, read); err != nil {
					return nil, err
				}
			}
		}
	}
}

// nextLevel drains the queue and returns the unseen places within the depth
// and place bounds, recording the others as the boundary.
func (w *placeWalk) nextLevel(view Options) []placeNode {
	selected := []placeNode{}
	for _, item := range w.queue {
		if w.seen[item.handle] {
			continue
		}
		w.seen[item.handle] = true
		if item.depth > view.HierarchyDepth || view.LinkedLimit > 0 && len(w.places)+len(selected) >= view.LinkedLimit {
			w.boundary = append(w.boundary, item.handle)
			continue
		}
		selected = append(selected, item)
	}
	w.queue = nil
	return selected
}

// visitPlace keeps one read place and queues the places in its directions.
func (l *Reader) visitPlace(ctx context.Context, walk *placeWalk, item placeNode, read func(context.Context, resource.Type, string) (resource.Object, error)) error {
	place, err := read(ctx, resource.Places, item.handle)
	if err != nil {
		return err
	}
	walk.places = append(walk.places, place)
	if item.direction&upward != 0 {
		parents, _, err := place.ObjectsField("placeref_list")
		if err != nil {
			return err
		}
		for _, parent := range parents {
			walk.queue = append(walk.queue, placeNode{handle: parent.Str("ref"), depth: item.depth + 1, direction: upward})
		}
	}
	if item.direction&downward == 0 {
		return nil
	}
	refs, err := l.researchIncoming(ctx, resource.Places, item.handle)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if ref.Type == resource.Places {
			walk.queue = append(walk.queue, placeNode{handle: ref.Handle, depth: item.depth + 1, direction: downward})
		}
	}
	return nil
}

// warmPlaceLevel reads one hierarchy level's places, and the backlinks of
// those followed downward, in shared batches; records already read are not
// requested again.
func (l *Reader) warmPlaceLevel(ctx context.Context, nodes []placeNode) error {
	handles, refs := make([]string, len(nodes)), []resource.Reference{}
	for i, node := range nodes {
		handles[i] = node.handle
		if node.direction&downward != 0 {
			refs = append(refs, resource.Reference{Type: resource.Places, Handle: node.handle})
		}
	}
	if err := l.warmResearchIncoming(ctx, refs); err != nil {
		return err
	}
	return l.Batch(ctx, resource.Places, handles)
}
