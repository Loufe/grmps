package cli

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/resource"
)

type diagnostics struct {
	mu                sync.Mutex
	out               io.Writer
	json              bool
	verbose, progress bool
	timings           bool
	performance       performanceCounters
	started           time.Time
	requests          int
	bytes             int64
	httpTime          time.Duration
	hits, misses      int
	phases            map[string]phaseTiming
	lastProgress      map[string]time.Time
}

type phaseTiming struct {
	calls   int
	elapsed time.Duration
}

// diagnosticHead begins every JSON diagnostic line: what it reports and the line text output prints.
type diagnosticHead struct {
	Diagnostic string `json:"diagnostic"`
	Message    string `json:"message,omitempty"`
}

// emit writes line, a document that begins with head, as JSON, or head's message as text.
func (d *diagnostics) emit(head diagnosticHead, line any) {
	// Observability is best effort: diagnostic output must not interrupt a write workflow.
	if d.json {
		if encoded, err := resource.Encode(line); err == nil {
			_, _ = d.out.Write(encoded)
		}
	} else {
		_, _ = fmt.Fprintln(d.out, head.Message)
	}
}

// requestDiagnostic is one HTTP request in --verbose diagnostics.
type requestDiagnostic struct {
	diagnosticHead
	requestReport
	Bytes  int64 `json:"bytes"`
	Failed bool  `json:"failed"`
}

func (d *diagnostics) request(metric gramps.RequestMetric) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.requests++
	d.bytes += metric.Bytes
	d.httpTime += metric.Elapsed
	if d.timings {
		d.performance.request(metric)
	}
	if !d.verbose {
		return
	}
	head := diagnosticHead{"request", fmt.Sprintf("%s %s: status %d, %s, %d bytes, phase %s, timeout %s", metric.Method, metric.Path, metric.Status, metric.Elapsed.Round(time.Microsecond), metric.Bytes, metric.Phase, metric.Timeout)}
	d.emit(head, requestDiagnostic{head, reportRequest(metric), metric.Bytes, metric.Failed})
}

// requestReport describes one HTTP request in --verbose diagnostics and
// error reports.
type requestReport struct {
	Method         string  `json:"method"`
	Path           string  `json:"path"`
	Status         int     `json:"status"`
	Phase          string  `json:"phase"`
	RequestWritten bool    `json:"request_written"`
	StartedAt      string  `json:"started_at"`
	FinishedAt     string  `json:"finished_at"`
	DeadlineAt     string  `json:"deadline_at"`
	TimeoutMS      float64 `json:"timeout_ms"`
	ElapsedMS      float64 `json:"elapsed_ms"`
}

func reportRequest(metric gramps.RequestMetric) requestReport {
	return requestReport{
		Method: metric.Method, Path: metric.Path, Status: metric.Status, Phase: metric.Phase, RequestWritten: metric.RequestWritten,
		StartedAt: metric.Started.Format(time.RFC3339Nano), FinishedAt: metric.Finished.Format(time.RFC3339Nano), DeadlineAt: metric.Deadline.Format(time.RFC3339Nano),
		TimeoutMS: float64(metric.Timeout.Microseconds()) / 1000, ElapsedMS: float64(metric.Elapsed.Microseconds()) / 1000,
	}
}

// progressDiagnostic is a workflow's progress, with its phase's position once it has one.
type progressDiagnostic struct {
	diagnosticHead
	*phaseProgress
}

// phaseProgress is how far a phase has come.
type phaseProgress struct {
	Phase   string `json:"phase"`
	Current int    `json:"current"`
	Total   int    `json:"total"`
	Final   bool   `json:"final"`
}

// statsDiagnostic closes --verbose diagnostics with the run's totals and the time spent in each phase.
type statsDiagnostic struct {
	diagnosticHead
	Requests      int                    `json:"requests"`
	ResponseBytes int64                  `json:"response_bytes"`
	HTTPMS        float64                `json:"http_ms"`
	ElapsedMS     float64                `json:"elapsed_ms"`
	CacheHits     int                    `json:"cache_hits"`
	CacheMisses   int                    `json:"cache_misses"`
	PhaseTimings  map[string]phaseReport `json:"phase_timings"`
}

// phaseReport is how often a phase ran and how long it took in all.
type phaseReport struct {
	Calls     int     `json:"calls"`
	ElapsedMS float64 `json:"elapsed_ms"`
}

func (d *diagnostics) event(event observe.Event) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if event.Kind == "progress" {
		if !d.progress && !d.verbose {
			return
		}
		if !d.verbose && event.Phase != "" {
			if d.lastProgress == nil {
				d.lastProgress = map[string]time.Time{}
			}
			now := time.Now()
			if last, ok := d.lastProgress[event.Phase]; ok && now.Sub(last) < time.Second && !event.Final {
				return
			}
			d.lastProgress[event.Phase] = now
		}
		line := progressDiagnostic{diagnosticHead: diagnosticHead{event.Kind, event.Message}}
		if event.Phase != "" {
			line.phaseProgress = &phaseProgress{Phase: event.Phase, Current: event.Current, Total: event.Total, Final: event.Final}
		}
		d.emit(line.diagnosticHead, line)
		return
	}
	if event.Kind == observe.RecordCreation {
		if d.timings {
			d.performance.created(event.Total)
		}
		return
	}
	if !d.verbose && !d.timings {
		return
	}
	if event.Kind == "timing" {
		if d.phases == nil {
			d.phases = map[string]phaseTiming{}
		}
		phase := d.phases[event.Message]
		phase.calls++
		phase.elapsed += event.Elapsed
		d.phases[event.Message] = phase
		return
	}
	switch event.Kind {
	case "cache_hit":
		d.hits++
	case "cache_miss":
		d.misses++
	}
	if d.verbose {
		head := diagnosticHead{event.Kind, event.Message}
		d.emit(head, head)
	}
}

func (d *diagnostics) finish() {
	if !d.verbose && !d.timings {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	elapsed := time.Since(d.started)
	phases := map[string]phaseReport{}
	for name, phase := range d.phases {
		phases[name] = phaseReport{Calls: phase.calls, ElapsedMS: float64(phase.elapsed.Microseconds()) / 1000}
	}
	head := diagnosticHead{"stats", fmt.Sprintf("Requests: %d; response bytes: %d; HTTP time: %s; elapsed: %s; lookup cache: %d hits, %d misses", d.requests, d.bytes, d.httpTime.Round(time.Microsecond), elapsed.Round(time.Microsecond), d.hits, d.misses)}
	report := statsDiagnostic{
		diagnosticHead: head, Requests: d.requests, ResponseBytes: d.bytes,
		HTTPMS: float64(d.httpTime.Microseconds()) / 1000, ElapsedMS: float64(elapsed.Microseconds()) / 1000,
		CacheHits: d.hits, CacheMisses: d.misses, PhaseTimings: phases,
	}
	if d.timings {
		d.performance.emit(d.out, report)
		return
	}
	d.emit(head, report)
	if !d.json {
		for _, name := range []string{"preflight", "originals", "record_batch", "record_read", "record_write", "family_write", "progress_save"} {
			if phase, ok := d.phases[name]; ok {
				_, _ = fmt.Fprintf(d.out, "%s: %d calls, %s (includes nested phases)\n", name, phase.calls, phase.elapsed.Round(time.Microsecond))
			}
		}
	}
}

// noticeWriter keeps ordinary queue/pagination notices compatible with JSON
// errors and diagnostics. It never receives record or request bodies.
type noticeWriter struct{ out io.Writer }

func (w noticeWriter) Write(data []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		notice, err := resource.Encode(diagnosticHead{"notice", line})
		if err == nil {
			_, err = w.out.Write(notice)
		}
		if err != nil {
			return 0, err
		}
	}
	return len(data), nil
}

func (a *app) diagnosticWriter(cmd *cobra.Command) io.Writer {
	if a.errorFormat == "json" {
		return noticeWriter{out: cmd.ErrOrStderr()}
	}
	return cmd.ErrOrStderr()
}
