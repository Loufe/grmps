package job

import (
	"encoding/json"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
)

func (r Report) RenderText(p *output.Layout) {
	p.Fields(output.Field("Job", r.JobID), output.Field("State", r.State), output.Field("Complete", r.Complete))
	if r.Result != nil {
		renderResult(p, *r.Result)
	}
	if !r.Complete && !r.State.Terminal() {
		renderFollow(p, r.JobID)
	}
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
	return output.Command("server-job wait", nil, id)
}

func (r DownloadReport) RenderText(p *output.Layout) {
	p.Fields(output.Field("Job", r.JobID), output.Field("State", r.State))
	p.Document(r.Delivery)
}

func (d Delivery) RenderText(p *output.Layout) {
	p.Fields(output.Field("Downloaded", d.Downloaded))
	if d.Download != nil {
		p.Document(*d.Download)
	}
}

func (d Download) RenderText(p *output.Layout) {
	p.Fields(output.Field("Bytes", d.Bytes), output.Field("Media type", d.MIME), output.Field("Artifact URL", d.ResultURL))
}

func (s Status) RenderText(p *output.Layout) {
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
}

// Catalog is the native job list response, shown as one row per job.
type Catalog []byte

func (catalog Catalog) RenderText(p *output.Layout) {
	var records []map[string]any
	if err := jsoninput.Decode(catalog, &records); err != nil {
		p.Fail(err)
		return
	}
	rows := make([][]string, len(records))
	for i, record := range records {
		rows[i] = []string{text(record, "task_id"), text(record, "name"), text(record, "state"), text(record, "created_at"), text(record, "user_name")}
	}
	p.Section("Server jobs", len(rows), func(p *output.Layout) {
		p.Table([]string{"Job", "Operation", "State", "Started", "User"}, rows)
	})
}
