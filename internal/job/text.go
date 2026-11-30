package job

import (
	"encoding/json"
	"io"
	"strings"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
)

func (r Report) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Job", r.JobID), output.Field("State", r.State), output.Field("Complete", r.Complete))
	if r.Result != nil {
		renderResult(p, *r.Result)
	}
	if !r.Complete && !r.State.Terminal() {
		renderFollow(p, r.JobID)
	}
	return p.Err()
}

func renderResult(p *output.Layout, result any) {
	if record := nativeObject(result); record != nil {
		p.Fields(output.Field("Artifact", text(record, "file_name")), output.Field("Artifact URL", text(record, "url")))
		return
	}
	switch value := result.(type) {
	case string, json.Number, bool:
		p.Fields(output.Field("Result", value))
	case []any:
		p.Linef("Result entries: %d", len(value))
	}
}

func renderFollow(p *output.Layout, id string) {
	if id == "" {
		return
	}
	p.Fields(output.Field("Follow", WaitCommand(id)))
}

// WaitCommand returns a copyable command for observing an existing job.
func WaitCommand(id string) string {
	arg := output.ShellWord(id)
	if strings.HasPrefix(id, "-") {
		arg = "-- " + arg
	}
	return "grmps server-job wait " + arg
}

func (r DownloadReport) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Job", r.JobID), output.Field("State", r.State), output.Field("Downloaded", r.Downloaded))
	if r.Download != nil {
		p.Document(*r.Download)
	}
	return p.Err()
}

func (d Download) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Bytes", d.Bytes), output.Field("Media type", d.MIME), output.Field("Artifact URL", d.ResultURL))
	return p.Err()
}

func (s Status) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Job", text(s.Record, "task_id")), output.Field("State", s.State()),
		output.Field("Operation", text(s.Record, "name")), output.Field("Started", text(s.Record, "created_at")),
		output.Field("User", text(s.Record, "user_name")), output.Field("Info", s.Info()))
	if result := s.Record["result_object"]; result != nil {
		renderResult(p, result)
	} else if s.State() == Success {
		p.Fields(output.Field("Result", text(s.Record, "result")))
	}
	if !s.State().Terminal() {
		renderFollow(p, text(s.Record, "task_id"))
	}
	return p.Err()
}

// Catalog is the native job list response, shown as one row per job.
type Catalog []byte

func (catalog Catalog) WriteText(w io.Writer) error {
	var records []map[string]any
	if err := jsoninput.Decode(catalog, &records); err != nil {
		return err
	}
	p := output.NewText(w)
	rows := make([][]string, len(records))
	for i, record := range records {
		rows[i] = []string{text(record, "task_id"), text(record, "name"), text(record, "state"), text(record, "created_at"), text(record, "user_name")}
	}
	p.Section("Server jobs", len(rows), func(p *output.Layout) {
		p.Table([]string{"Job", "Operation", "State", "Started", "User"}, rows)
	})
	return p.Err()
}
