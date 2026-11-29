package endpoint

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func (r TreeVerification) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Tree", r.Tree))
	if r.Report != nil {
		p.Document(*r.Report)
	}
	if f := r.VerificationFindings; f != nil {
		p.Fields(output.Field("Errors", f.Errors), output.Field("Warnings", f.Warnings))
		p.Section("Findings", f.Count, func(p *output.Layout) {
			for _, issue := range f.Issues {
				p.Document(issue)
			}
		})
		if f.Count != f.Total {
			p.Linef("%d of %d findings selected. Remove filters for all findings.", f.Count, f.Total)
		}
	}
	return p.Err()
}

func (r ArtifactResult) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Plugin", r.Plugin))
	if r.JobID != "" || r.Artifact != nil {
		report := job.Report{JobID: r.JobID, State: job.State(r.State), Complete: r.Complete}
		if r.Artifact != nil && r.Download == nil {
			report.Result = &r.Artifact
		}
		p.Document(report)
	}
	if r.Download != nil {
		p.Document(*r.Download)
	}
	return p.Err()
}

func (support OCRSupport) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("OCR available", support.Available), output.Field("API version", support.APIVersion))
	p.Lines("Languages", support.Languages)
	return p.Err()
}

func (r OCRResult) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(r.GrampsID)
	p.Fields(output.Field("Language", r.Language), output.Field("Format", r.Format), output.Field("Checksum", r.Checksum))
	if r.JobID != "" {
		p.Document(job.Report{JobID: r.JobID, State: job.State(r.State), Complete: r.Complete})
	}
	if r.Bytes != nil {
		p.Fields(output.Field("Bytes", *r.Bytes))
	}
	switch {
	case r.Text != nil:
		p.Block(*r.Text)
	case r.HOCR != nil:
		p.Block(*r.HOCR)
	case r.Data != nil:
		p.Line(output.ServerValue("", r.Data))
	}
	return p.Err()
}

func (d FaceDetection) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(d.GrampsID, d.Path)
	p.Fields(output.Field("Content type", d.MIME), output.Field("Checksum", d.Checksum))
	rows := make([][]string, len(d.Faces))
	for i, face := range d.Faces {
		rows[i] = []string{strconv.Itoa(face.Index), fmt.Sprint(face.Region)}
	}
	p.Section("Faces", len(rows), func(p *output.Layout) { p.Table([]string{"Index", "Crop"}, rows) })
	p.Section("References", len(d.References), func(p *output.Layout) {
		for _, ref := range d.References {
			p.Linef("%s (media reference %d)", ref.TextLabel(), ref.Index)
		}
	})
	return p.Err()
}

func (r SyncState) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Tree", r.Tree), output.Field("Server", r.Server), output.Field("User", r.User),
		output.Field("Can apply", r.CanApply), output.Field("Transaction", r.Snapshot.Transaction), output.Field("SHA256", r.Snapshot.SHA256))
	output.Counts(p, "Records", r.Snapshot.Counts)
	return p.Err()
}

func (r SyncChangeList) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Tree", r.Tree), output.Field("After transaction", r.AfterID),
		output.Field("Through transaction", r.ThroughID), output.Field("Baseline candidate", r.BaselineCandidate))
	more := ""
	if r.NextAfterID != "" {
		more = "continue with --after-id " + r.NextAfterID
	}
	r.RenderText(p, "Transactions", more, []string{"Transaction", "Time (UTC)", "Description", "Changes"}, func(entry resource.Object) []string {
		return []string{entry.Str("id"), transactionTime(entry), entry.Str("description"), changeCounts(resource.List(entry["changes"]))}
	})
	return p.Err()
}

func (r BookmarkState) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(bookmarkLabel(r.Record))
	p.Fields(output.Field("Namespace", r.Namespace), output.Field("Bookmarked", r.Bookmarked), output.Field("Record exists", r.RecordExists))
	return p.Err()
}

func bookmarkLabel(record resource.Object) string {
	parts := []string{record.Str("gramps_id")}
	for _, key := range []string{"name", "title", "description", "page"} {
		if value := record.Str(key); value != "" {
			parts = append(parts, value)
			break
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func (r BookmarkListing) WriteText(w io.Writer) error {
	p := output.NewText(w)
	if r.BookmarkNamespace != nil {
		renderBookmarks(p, *r.BookmarkNamespace)
	}
	for _, namespace := range r.Namespaces {
		renderBookmarks(p, namespace)
	}
	if len(r.Unresolved) > 0 {
		p.Linef("Unresolved namespaces: %d", len(r.Unresolved))
	}
	return p.Err()
}

func renderBookmarks(p *output.Layout, r BookmarkNamespace) {
	p.Section(r.Namespace, r.Count, func(p *output.Layout) {
		for _, record := range r.Bookmarks {
			p.Line(bookmarkLabel(record))
		}
		if len(r.Dangling) > 0 {
			p.Linef("Missing records: %d", len(r.Dangling))
		}
	})
}

func (r BrowserBookmarkReport) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Tree", r.Tree), output.Field("Output", r.File))
	output.Counts(p, "Bookmarks", r.Counts)
	return p.Err()
}

type SyncTokenList []SyncTokenInfo

func (l SyncTokenList) WriteText(w io.Writer) error {
	p := output.NewText(w)
	rows := make([][]string, len(l))
	for i, token := range l {
		last := ""
		if token.LastUsedAt != nil {
			last = *token.LastUsedAt
		}
		rows[i] = []string{strconv.FormatInt(token.ID, 10), token.Label, token.CreatedAt, last}
	}
	p.Section("Sync devices", len(l), func(p *output.Layout) { p.Table([]string{"ID", "Label", "Created", "Last used"}, rows) })
	return p.Err()
}
