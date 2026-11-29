package endpoint

import (
	"cmp"
	"context"
	"io"
	"maps"
	"net/url"
	"slices"
	"strconv"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

// ServerStatus retains the server's metadata response and field order in JSON.
type ServerStatus struct {
	Body []byte
}

func ReadServerStatus(ctx context.Context, client *gramps.Client, query url.Values) (ServerStatus, error) {
	response, err := client.Get(ctx, "metadata/", query)
	if err != nil {
		return ServerStatus{}, err
	}
	return ServerStatus{Body: response.Body}, nil
}

func (s ServerStatus) WriteText(w io.Writer) error {
	metadata, err := resource.DecodeJSON[resource.Object](s.Body, "server returned invalid metadata")
	if err != nil {
		return err
	}
	p := output.NewText(w)
	db := metadata.Obj("database")
	p.Fields(output.Field("Tree", cmp.Or(db.Str("name"), db.Str("id"))))
	components := []string{"gramps", "gramps_webapi", "gramps_ql", "gramps_object_query_language", "yclade", "gramps_web", "python"}
	versions := make([][]string, 0, len(components))
	for _, key := range components {
		if version := metadata.Obj(key).Str("version"); version != "" {
			versions = append(versions, []string{key, version})
		}
	}
	p.Section("Versions", len(versions), func(p *output.Layout) {
		p.Table([]string{"Component", "Version"}, versions)
	})
	renderNativeCounts(p, metadata.Obj("object_counts"))
	renderServerDetails(p, metadata)
	return p.Err()
}

func renderServerDetails(p *output.Layout, metadata resource.Object) {
	server := metadata.Obj("server")
	p.Fields(output.Field("Researcher", metadata.Obj("researcher").Str("name")),
		output.Field("Multiple trees", server["multi_tree"]), output.Field("Background jobs", server["task_queue"]),
		output.Field("Semantic search", server["semantic_search"]), output.Field("OCR", server["ocr"]),
		output.Field("Face detection", server["face_detection"]), output.Field("Email", server["email"]))
	if deprecations := resource.List(metadata["deprecations"]); len(deprecations) > 0 {
		p.Section("Deprecations", len(deprecations), func(p *output.Layout) {
			for _, entry := range deprecations {
				p.Line(entry.Str("option"), entry.Str("message"))
			}
		})
	}
	if surnames, ok := metadata["surnames"].([]any); ok {
		nativeTypeValues(p, "Surnames", surnames)
	}
}

func renderNativeCounts(p *output.Layout, object resource.Object) {
	if len(object) == 0 {
		return
	}
	p.Section("Records by type", len(object), func(p *output.Layout) {
		rows := make([][]string, 0, len(object))
		for _, key := range slices.Sorted(maps.Keys(object)) {
			rows = append(rows, []string{key, object.Str(key)})
		}
		p.Table([]string{"Type", "Count"}, rows)
	})
}

func (s SearchIndexState) WriteText(w io.Writer) error {
	p := output.NewText(w)
	db, _ := s.Database.(map[string]any)
	counts, _ := s.ObjectCounts.(map[string]any)
	p.Fields(output.Field("Tree", cmp.Or(resource.Object(db).Str("name"), resource.Object(db).Str("id"))),
		output.Field("Gramps Web API", s.APIVersion),
		output.Field("Indexed records", s.Index["count"]), output.Field("Building", s.Building))
	renderNativeCounts(p, counts)
	if s.ObservedJob != nil {
		p.Document(job.Status{Record: s.ObservedJob})
	}
	return p.Err()
}

func (r SearchIndexRebuild) WriteText(w io.Writer) error {
	p := output.NewText(w)
	mode := "incremental"
	if r.Full {
		mode = "full"
	}
	p.Fields(output.Field("Search index", "full-text"), output.Field("Mode", mode))
	if r.Report != nil {
		p.Document(*r.Report)
	}
	if r.StatusVerified != nil {
		p.Fields(output.Field("Status verified", *r.StatusVerified))
	}
	if r.Status != nil {
		p.Document(*r.Status)
	}
	return p.Err()
}

func (r CapabilityReport) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Tested versions", r.TestedVersions))
	p.Table([]string{"Contract", "Gramps Web API", "Gramps", "Operations"}, [][]string{
		{"Live", r.Live.APIVersion, r.Live.GrampsVersion, strconv.Itoa(r.Live.Operations)},
		{"Pinned", r.Pinned.APIVersion, r.Pinned.GrampsVersion, strconv.Itoa(r.Pinned.Operations)},
	})
	if r.Live.AdvertisedAPIVersion != r.Live.APIVersion {
		p.Fields(output.Field("Advertised API version", r.Live.AdvertisedAPIVersion))
	}
	r.renderDifferences(p)
	return p.Err()
}

func (r CapabilityReport) renderDifferences(p *output.Layout) {
	p.Section("Missing operations", len(r.Operations.Missing), func(p *output.Layout) {
		for _, operation := range r.Operations.Missing {
			p.Line(operation.Method, operation.Path, operation.Coverage, operation.Use)
		}
	})
	p.Lines("Added operations", r.Operations.Added)
	p.Lines("Missing schemas", r.Schemas.Missing)
	p.Lines("Added schemas", r.Schemas.Added)
	p.Section("Changed schemas", len(r.Schemas.Changed), func(p *output.Layout) {
		for _, change := range r.Schemas.Changed {
			p.Line(change.Schema)
			p.Indent(func(p *output.Layout) {
				p.Lines("Missing fields", change.MissingFields)
				p.Lines("Added fields", change.AddedFields)
			})
		}
	})
	p.Section("Native field differences", len(r.NativeFieldDifferences), func(p *output.Layout) {
		for _, difference := range r.NativeFieldDifferences {
			p.Line(difference.Class+"."+difference.Field, "native="+strconv.FormatBool(difference.Native), "writable="+strconv.FormatBool(difference.Writable))
		}
	})
}

func (t TypeValues) WriteText(w io.Writer) error {
	p := output.NewText(w)
	if t.Default != nil {
		nativeTypeValues(p, "Built-in", t.Default)
	}
	if t.Custom != nil {
		nativeTypeValues(p, "Custom", t.Custom)
	}
	return p.Err()
}

func nativeTypeValues(p *output.Layout, label string, value any) {
	switch values := value.(type) {
	case []any:
		names := make([]string, 0, len(values))
		for _, item := range values {
			if name, ok := item.(string); ok {
				names = append(names, name)
			}
		}
		p.Lines(label, names)
	case map[string]any:
		p.Section(label, len(values), func(p *output.Layout) {
			for _, name := range slices.Sorted(maps.Keys(values)) {
				nativeTypeValues(p, name, values[name])
			}
		})
	default:
		if value != nil {
			p.Fields(output.Field(label, value))
		}
	}
}
