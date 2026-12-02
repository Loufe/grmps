// Package schema owns the pinned Gramps Web API contract: the embedded OpenAPI
// document, native query model and field titles, resolved record schemas,
// input validation, native field adjustments and offline field discovery. It
// is a leaf below resource and works on decoded JSON values.
package schema

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/Loufe/grmps/internal/jsoninput"
)

// OpenAPIVersion is the MAJOR.MINOR Gramps Web API release grmps is
// verified against; the embedded documents come from one of its releases.
const OpenAPIVersion = "3.26"

// GrampsVersion is the MAJOR.MINOR native Gramps release verified with
// OpenAPIVersion.
const GrampsVersion = "6.0"

//go:embed openapi.json
var openAPIJSON []byte

// Node is a pinned OpenAPI schema node. Name is the component a resolved node
// came from, used to choose its native class; it is never decoded.
type Node struct {
	Ref        string           `json:"$ref"`
	Type       string           `json:"type"`
	Properties map[string]*Node `json:"properties"`
	Items      *Node            `json:"items"`
	AllOf      []*Node          `json:"allOf"`
	Enum       []any            `json:"enum"`
	Nullable   bool             `json:"nullable"`
	ReadOnly   bool             `json:"readOnly"`
	Required   []string         `json:"required"`
	Name       string           `json:"-"`
}

// Kind names a record type by its API collection and singular native type.
type Kind struct{ Name, Singular string }

// Class is the native class of a kind's records.
func (k Kind) Class() string {
	return strings.ToUpper(k.Singular[:1]) + k.Singular[1:]
}

type specification struct {
	Info       struct{ Version string }
	Components struct{ Schemas map[string]*Node }
	Paths      map[string]struct{ Get, Post, Put, Patch, Delete *Operation }
}

// Operation is a pinned endpoint's parameters, request body media types and
// documented responses by status, where "default" is the error response.
type Operation struct {
	Parameters  []map[string]any
	RequestBody struct{ Content map[string]json.RawMessage }
	Responses   map[string]json.RawMessage
}

func (spec specification) operation(path, method string) *Operation {
	item := spec.Paths[path]
	switch strings.ToLower(method) {
	case "get":
		return item.Get
	case "post":
		return item.Post
	case "put":
		return item.Put
	case "patch":
		return item.Patch
	case "delete":
		return item.Delete
	}
	return nil
}

var pinnedSpec = sync.OnceValue(func() specification {
	var spec specification
	if err := jsoninput.Decode(openAPIJSON, &spec); err != nil {
		panic(fmt.Sprintf("invalid embedded OpenAPI specification: %v", err))
	}
	if !releaseOf(spec.Info.Version, OpenAPIVersion) {
		panic("embedded OpenAPI version is not a release of OpenAPIVersion")
	}
	return spec
})

// releaseOf reports whether a version an embedded document records, which
// the generators copy from the pinned image, is a release of minor.
func releaseOf(version, minor string) bool {
	return strings.HasPrefix(version, minor+".")
}

// FindOperation returns the pinned operation, or nil when the API lacks it.
func FindOperation(path, method string) *Operation {
	return pinnedSpec().operation(path, method)
}

// Component returns a pinned component schema, unresolved and shared; never
// modify it.
func Component(name string) *Node { return pinnedSpec().Components.Schemas[name] }

// Operations lists the pinned operations as sorted "METHOD PATH".
func Operations() []string { return pinnedSpec().operations() }

// operations lists a document's operations as sorted "METHOD PATH".
func (spec specification) operations() []string {
	var operations []string
	for path := range spec.Paths {
		for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
			if spec.operation(path, method) != nil {
				operations = append(operations, method+" "+path)
			}
		}
	}
	slices.Sort(operations)
	return operations
}

// CanCreateJSON excludes binary-only creation endpoints, such as media upload.
func CanCreateJSON(kind Kind) bool {
	operation := pinnedSpec().operation("/api/"+kind.Name+"/", "post")
	if operation == nil {
		return false
	}
	_, exists := operation.RequestBody.Content["application/json"]
	return exists
}

// Resolved schemas are shared read-only values: callers never modify them, so
// each record type and each pinned schema node is resolved once per process.
var (
	recordSchemas   sync.Map // type name -> resolution
	resolvedSchemas sync.Map // *Node -> resolution
	emptySchema     = &Node{}
)

type resolution struct {
	schema *Node
	err    error
}

// Record returns the resolved schema of a kind's records. The result is
// shared; never modify it.
func Record(kind Kind) (*Node, error) {
	if cached, ok := recordSchemas.Load(kind.Name); ok {
		resolution := cached.(resolution)
		return resolution.schema, resolution.err
	}
	s, err := buildRecordSchema(kind)
	recordSchemas.Store(kind.Name, resolution{s, err})
	return s, err
}

// Resolve resolves a schema node from the pinned specification or a cached
// record schema. The result is shared; never modify it.
func Resolve(s *Node) (*Node, error) {
	if s == nil {
		return emptySchema, nil
	}
	if s.Ref == "" && len(s.AllOf) == 0 {
		return s, nil // Already resolved, including synthetic discovery nodes.
	}
	if cached, ok := resolvedSchemas.Load(s); ok {
		resolution := cached.(resolution)
		return resolution.schema, resolution.err
	}
	out, err := resolveSchema(s, map[string]bool{})
	resolvedSchemas.Store(s, resolution{out, err})
	return out, err
}

func buildRecordSchema(kind Kind) (*Node, error) {
	name := kind.Class()
	if _, ok := pinnedSpec().Components.Schemas[name]; !ok {
		return nil, fmt.Errorf("no embedded schema for %s", kind.Name)
	}
	root, err := resolveSchema(&Node{Ref: "#/components/schemas/" + name}, map[string]bool{})
	if err != nil {
		return nil, err
	}
	if kind.Name == "sources" || kind.Name == "citations" {
		// The pinned API advertises these as ordinary Attributes.
		attributes := *root.Properties["attribute_list"]
		item, err := resolveSchema(attributes.Items, map[string]bool{})
		if err != nil {
			return nil, err
		}
		applyNativeFields(item, "SrcAttribute")
		attributes.Items = item
		root.Properties["attribute_list"] = &attributes
	}
	return root, nil
}

func resolveSchema(s *Node, seen map[string]bool) (*Node, error) {
	if s == nil {
		return &Node{}, nil
	}
	out := *s
	out.Properties = maps.Clone(s.Properties)
	if s.Ref != "" {
		name, ok := strings.CutPrefix(s.Ref, "#/components/schemas/")
		if !ok || seen[name] {
			return nil, fmt.Errorf("unsupported or cyclic schema reference %s", s.Ref)
		}
		base := pinnedSpec().Components.Schemas[name]
		if base == nil {
			return nil, fmt.Errorf("missing schema reference %s", s.Ref)
		}
		branch := maps.Clone(seen)
		branch[name] = true
		resolved, err := resolveSchema(base, branch)
		if err != nil {
			return nil, err
		}
		out.Ref, out.Name = "", name
		mergeSchema(&out, resolved)
		applyNativeFields(&out, mapClass(name))
	}
	for _, part := range s.AllOf {
		resolved, err := resolveSchema(part, seen)
		if err != nil {
			return nil, err
		}
		mergeSchema(&out, resolved)
	}
	out.AllOf = nil
	return &out, nil
}

func mergeSchema(out, base *Node) {
	if out.Type == "" {
		out.Type = base.Type
	}
	if out.Name == "" {
		out.Name = base.Name
	}
	if out.Properties == nil {
		out.Properties = map[string]*Node{}
	}
	for key, property := range base.Properties {
		if _, exists := out.Properties[key]; !exists {
			out.Properties[key] = property
		}
	}
	if out.Items == nil {
		out.Items = base.Items
	}
	if len(out.Enum) == 0 {
		out.Enum = base.Enum
	}
	out.Required = append(slices.Clone(out.Required), base.Required...)
	out.ReadOnly = out.ReadOnly || base.ReadOnly
	out.Nullable = out.Nullable || base.Nullable
}
