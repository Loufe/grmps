package output

import (
	"maps"
	"slices"
	"strconv"
)

// Lines writes a section of individual entries.
func (p *Layout) Lines(label string, values []string) {
	p.Section(label, len(values), func(p *Layout) {
		for _, value := range values {
			p.Line(value)
		}
	})
}

// Counts writes stable rows for counts by category.
func Counts[K ~string](p *Layout, label string, counts map[K]int) {
	p.Section(label, len(counts), func(p *Layout) {
		rows := make([][]string, 0, len(counts))
		for _, key := range slices.Sorted(maps.Keys(counts)) {
			rows = append(rows, []string{string(key), strconv.Itoa(counts[key])})
		}
		p.Table([]string{"Category", "Count"}, rows)
	})
}
