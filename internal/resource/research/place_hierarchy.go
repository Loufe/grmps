package research

import (
	"context"

	"github.com/Loufe/grmps/internal/resource"
)

// Hierarchy is the places around a root place: the places read, the parent links between them with each reference's historical date, and the unread boundary within the depth and place bounds.
type Hierarchy struct {
	Root      string            `json:"root"`
	Nodes     []resource.Object `json:"nodes"`
	Links     []HierarchyLink   `json:"links"`
	Count     int               `json:"count"`
	Complete  bool              `json:"complete"`
	Boundary  []string          `json:"boundary"`
	Depth     int               `json:"depth"`
	MaxPlaces int               `json:"max_places"`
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
	return Hierarchy{Root: root, Nodes: nodes, Links: links, Count: len(nodes), Complete: len(walk.boundary) == 0, Boundary: walk.boundary, Depth: l.view.HierarchyDepth, MaxPlaces: l.view.LinkedLimit}, nil
}

type placeNode struct {
	handle string
	depth  int
}

// placeWalk is one root's breadth-first walk: its queue, visited set, the
// places it read in order and the unread boundary handles.
type placeWalk struct {
	queue    []placeNode
	seen     map[string]bool
	places   []resource.Object
	boundary []string
}

// walkPlaceHierarchies walks each root's parents and child places. Every walk
// keeps its own order, visited set and place bound; each breadth-first level
// reads the eligible places and backlinks of all walks in shared batches.
// read returns the places kept in the walks: borrowed records when the walk
// only warms the cache, owned copies when they are rendered.
func (l *Reader) walkPlaceHierarchies(ctx context.Context, roots []string, read func(context.Context, resource.Type, string) (resource.Object, error)) ([]placeWalk, error) {
	walks := make([]placeWalk, len(roots))
	for i, root := range roots {
		walks[i] = placeWalk{queue: []placeNode{{root, 0}}, seen: map[string]bool{}, boundary: []string{}}
	}
	for {
		selected := make([][]placeNode, len(walks))
		batch := []string{}
		for i := range walks {
			selected[i] = walks[i].nextLevel(l.view)
			for _, item := range selected[i] {
				batch = append(batch, item.handle)
			}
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

// visitPlace keeps one read place and queues its parents and child places.
func (l *Reader) visitPlace(ctx context.Context, walk *placeWalk, item placeNode, read func(context.Context, resource.Type, string) (resource.Object, error)) error {
	place, err := read(ctx, resource.Places, item.handle)
	if err != nil {
		return err
	}
	walk.places = append(walk.places, place)
	parents, _, err := place.ObjectsField("placeref_list")
	if err != nil {
		return err
	}
	for _, parent := range parents {
		walk.queue = append(walk.queue, placeNode{parent.Str("ref"), item.depth + 1})
	}
	refs, err := l.researchIncoming(ctx, resource.Places, item.handle)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if ref.Type == resource.Places {
			walk.queue = append(walk.queue, placeNode{ref.Handle, item.depth + 1})
		}
	}
	return nil
}

// warmPlaceLevel reads one hierarchy level's places and their backlinks in
// shared batches; records already read are not requested again.
func (l *Reader) warmPlaceLevel(ctx context.Context, handles []string) error {
	refs := make([]resource.Reference, len(handles))
	for i, handle := range handles {
		refs[i] = resource.Reference{Type: resource.Places, Handle: handle}
	}
	if err := l.warmResearchIncoming(ctx, refs); err != nil {
		return err
	}
	return l.Batch(ctx, resource.Places, handles)
}
