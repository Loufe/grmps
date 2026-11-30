package backup

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
)

func (r TreeBackup) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Tree export", r.Tree), output.Field("Bytes", r.TreeBytes),
		output.Field("Media records", r.MediaRecords), output.Field("Complete", r.Complete))
	if check := r.TransactionCheck; check != nil {
		state := "unchecked"
		if check.Unchanged != nil {
			state = "changed during backup"
			if *check.Unchanged {
				state = "unchanged during backup"
			}
		}
		p.Fields(output.Field("Tree consistency", state), output.Field("Before export", check.BeforeExport),
			output.Field("After export", check.AfterExport), output.Field("After media", check.AfterMedia),
			output.Field("Reason", check.Reason))
	}
	if r.MediaBackup != nil {
		r.renderText(p)
	}
	return p.Err()
}

func (r MediaBackup) renderText(p *output.Layout) {
	a := r.MediaAudit
	p.Fields(output.Field("Media archive", r.Media), output.Field("Bytes", r.MediaBytes),
		output.Field("Files", r.MediaFiles), output.Field("Matched originals", a.MatchedPaths),
		output.Field("Missing originals", a.MissingCount), output.Field("Shared paths", len(a.SharedPaths)),
		output.Field("Unreferenced files", len(a.UnreferencedPaths)))
	if len(a.Missing) > 0 {
		p.Section("Missing files", len(a.Missing), func(p *output.Layout) {
			for _, missing := range a.Missing {
				ids := make([]string, 0, len(missing.Records))
				for _, record := range missing.Records {
					if record.GrampsID != "" {
						ids = append(ids, record.GrampsID)
					}
				}
				p.Line(missing.Path, fmt.Sprintf("(%d references)", len(missing.Records)), strings.Join(ids, ", "))
			}
		})
	}
	if len(a.EmptyPaths) > 0 {
		p.Section("Media without an original path", len(a.EmptyPaths), func(p *output.Layout) {
			for _, record := range a.EmptyPaths {
				p.Line(record.GrampsID)
			}
		})
	}
}

func (r MirrorResult) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Media mirror", r.Directory), output.Field("Media records", r.MediaRecords),
		output.Field("Files", r.Files), output.Field("Unchanged", r.Unchanged),
		output.Field("Renamed", len(r.NamedByHandle)), output.Field("Complete", r.Complete))
	r.renderDownloads(p)
	if len(r.Pruned) > 0 {
		p.Lines("Pruned", r.Pruned)
	}
	if len(r.Failures) > 0 {
		p.Section("Failures", len(r.Failures), func(p *output.Layout) {
			for _, f := range r.Failures {
				p.Line(f.GrampsID, f.File, f.reason())
			}
		})
	}
	return p.Err()
}

func (r MirrorResult) renderDownloads(p *output.Layout) {
	unverified := make(map[string]bool, len(r.Unverified))
	for _, path := range r.Unverified {
		unverified[path] = true
	}
	p.Section("Downloaded", len(r.Downloaded), func(p *output.Layout) {
		for _, path := range r.Downloaded {
			status := ""
			if unverified[path] {
				status = "(server checksum unavailable)"
			}
			p.Line(path, status)
		}
	})
}

func (f MirrorFailure) reason() string {
	var api *gramps.APIError
	var request *gramps.RequestError
	switch {
	case errors.As(f.cause, &api):
		return fmt.Sprintf("Download returned HTTP %d", api.StatusCode)
	case errors.As(f.cause, &request):
		return "Download failed: " + request.TransportError()
	default:
		return f.Error
	}
}
