package cli

import (
	"io"
	"net/http"
	"strings"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

type performanceCounters struct {
	http      map[string]phaseTiming
	creations creationSubmissions
}

type creationSubmissions struct {
	Groups     int `json:"groups"`
	Records    int `json:"records"`
	Singletons int `json:"singleton_groups"`
}

type performanceReport struct {
	statsDiagnostic
	HTTPAttempts map[string]phaseReport `json:"http_attempts"`
	Creations    creationSubmissions    `json:"creation_submissions"`
}

func (p *performanceCounters) request(metric gramps.RequestMetric) {
	if p.http == nil {
		p.http = map[string]phaseTiming{}
	}
	group := requestGroup(metric)
	timing := p.http[group]
	timing.calls++
	timing.elapsed += metric.Elapsed
	p.http[group] = timing
}

func requestGroup(metric gramps.RequestMetric) string {
	route := strings.TrimSuffix(metric.Route, "/")
	if gramps.ReadOperation(metric.Method, metric.Route) {
		return "reads"
	}
	if route == "media" && metric.Method == http.MethodPost ||
		strings.HasPrefix(route, "media/") && strings.HasSuffix(route, "/file") && metric.Method == http.MethodPut {
		return "media_uploads"
	}
	base, _, hasHandle := strings.Cut(route, "/")
	_, typed := resource.Find(base)
	if metric.Method == http.MethodPost && !hasHandle && (typed || base == "objects") {
		return "record_creations"
	}
	if metric.Method == http.MethodPut && typed && hasHandle && strings.Count(route, "/") == 1 {
		return "record_edits"
	}
	return "other"
}

func (p *performanceCounters) created(records int) {
	p.creations.Groups++
	p.creations.Records += records
	if records == 1 {
		p.creations.Singletons++
	}
}

func (p *performanceCounters) emit(out io.Writer, report statsDiagnostic) {
	report.diagnosticHead = diagnosticHead{Diagnostic: "timings"}
	groups := map[string]phaseReport{}
	for _, group := range []string{"reads", "record_creations", "record_edits", "media_uploads", "other"} {
		timing := p.http[group]
		groups[group] = phaseReport{Calls: timing.calls, ElapsedMS: float64(timing.elapsed.Microseconds()) / 1000}
	}
	if encoded, err := resource.Encode(performanceReport{report, groups, p.creations}); err == nil {
		_, _ = out.Write(encoded)
	}
}
