package reconcile

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// rescanDependencyOrder is the original quadratic ordering: at each position it
// takes the first index whose dependencies are all done.
func rescanDependencyOrder(labels []string, dependencies [][]int) ([]int, error) {
	done := make([]bool, len(labels))
	order := make([]int, 0, len(labels))
	for len(order) < len(labels) {
		next := -1
		for i := range labels {
			if !done[i] && !slices.ContainsFunc(dependencies[i], func(dep int) bool { return !done[dep] }) {
				next = i
				break
			}
		}
		if next < 0 {
			blocked := []string{}
			for i, label := range labels {
				if !done[i] {
					blocked = append(blocked, label)
				}
			}
			return nil, fmt.Errorf("dependency cycle involving %s", strings.Join(blocked, ", "))
		}
		done[next] = true
		order = append(order, next)
	}
	return order, nil
}

func TestDependencyOrderMatchesInputOrderRescan(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	shapes := map[string][][]int{
		"independent":            {{}, {}, {}},
		"forward references":     {{3}, {}, {0, 3}, {}},
		"families before people": {{3, 4}, {3}, {4}, {}, {}},
		"repeated and chained":   {{1, 1}, {2}, {}, {0, 2}},
		"cycle":                  {{}, {2}, {1}, {0}},
		"self reference":         {{}, {1}, {}},
	}
	for n := range 8 {
		dependencies := make([][]int, 40)
		// A random rank orders the first shapes acyclically with both forward
		// and backward references; the rest ignore it and usually hold cycles.
		rank := random.Perm(len(dependencies))
		for i := range dependencies {
			for range random.IntN(4) {
				if dep := random.IntN(len(dependencies)); rank[dep] < rank[i] || n >= 4 {
					dependencies[i] = append(dependencies[i], dep)
				}
			}
		}
		shapes[fmt.Sprintf("random %d", n)] = dependencies
	}
	for name, dependencies := range shapes {
		t.Run(name, func(t *testing.T) {
			labels := make([]string, len(dependencies))
			for i := range labels {
				labels[i] = fmt.Sprintf("operation %d", i+1)
			}
			want, wantErr := rescanDependencyOrder(labels, dependencies)
			got, err := dependencyOrder(labels, dependencies)
			if fmt.Sprint(err) != fmt.Sprint(wantErr) || !slices.Equal(got, want) {
				t.Fatalf("dependencyOrder = %v, %v; want %v, %v", got, err, want, wantErr)
			}
		})
	}
}
