package schema

import (
	_ "embed"
	"strconv"
	"strings"
	"sync"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
)

// field_titles.json holds the English title the pinned Gramps get_schema()
// gives each field of its objects, by native class, with the class of a nested
// object or list item.
//
//go:embed field_titles.json
var fieldTitlesJSON []byte

type fieldTitle struct {
	Title string `json:"title"`
	Class string `json:"class"`
}

var fieldTitles = sync.OnceValue(func() map[string]map[string]fieldTitle {
	var titles struct {
		Gramps  string                           `json:"gramps_version"`
		Classes map[string]map[string]fieldTitle `json:"classes"`
	}
	if err := jsoninput.DecodeStrict(fieldTitlesJSON, &titles); err != nil {
		panic(err)
	}
	if !releaseOf(titles.Gramps, GrampsVersion) {
		panic("embedded field titles come from another Gramps release than the CLI pins")
	}
	return titles.Classes
})

// FieldLabel names a native field path of k's records for text output, such as
// event_ref_list[2].citation_list[0] as "Event references 3 › Citations 1":
// each field by its Gramps title, or its name with spaces for underscores when
// Gramps gives none, and each list position counted from 1. A reference's ref
// is named by the reference.
func (k Kind) FieldLabel(path string) string {
	class := ""
	if k.Singular != "" {
		class = k.Class()
	}
	var labels []string
	for segment := range strings.SplitSeq(path, ".") {
		name, index, indexed := strings.Cut(segment, "[")
		field := fieldTitles()[class][name]
		class = field.Class
		if name == "ref" && len(labels) > 0 {
			continue
		}
		label := field.Title
		if label == "" {
			label = output.ServerLabel(name)
		}
		if position, err := strconv.Atoi(strings.TrimSuffix(index, "]")); indexed && err == nil {
			label += " " + strconv.Itoa(position+1)
		}
		labels = append(labels, label)
	}
	return strings.Join(labels, " › ")
}
