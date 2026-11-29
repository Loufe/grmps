package endpoint

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

type HistoryPage struct{ resource.Page[resource.Object] }

func (h HistoryPage) WriteText(w io.Writer) error {
	p := output.NewText(w)
	rows := make([][]string, len(h.Records))
	for i, entry := range h.Records {
		rows[i] = []string{entry.Str("id"), transactionTime(entry), transactionUser(entry),
			entry.Str("description"), changeCounts(resource.List(entry["changes"]))}
	}
	p.Table([]string{"Transaction", "Time (UTC)", "User", "Description", "Changes"}, rows)
	h.Completeness(p, "use --page or increase --limit")
	return p.Err()
}

// Transaction preserves the server's transaction fields and renders its record changes.
type Transaction struct {
	Object resource.Object `json:",embed"`
}

func (h Transaction) WriteText(w io.Writer) error {
	entry := h.Object
	p := output.NewText(w)
	p.Line("Transaction", entry.Str("id"), entry.Str("description"))
	p.Fields(output.Field("Time (UTC)", transactionTime(entry)), output.Field("User", transactionUser(entry)))
	if entry["undo"] == true {
		p.Line("Undo transaction")
	}
	rows := resource.List(entry["changes"])
	p.Section("Record changes", len(rows), func(p *output.Layout) {
		for _, row := range rows {
			p.Document(transactionDiff(row))
		}
	})
	return p.Err()
}

type ObjectHistoryView struct{ Body []byte }

func (h ObjectHistoryView) WriteText(w io.Writer) error {
	var rows []resource.Object
	if err := jsoninput.Decode(h.Body, &rows); err != nil {
		return err
	}
	p := output.NewText(w)
	p.Section("Record history", len(rows), func(p *output.Layout) {
		for _, row := range rows {
			p.Line("Transaction", row.Str("transaction_id"), transactionTime(row), transactionUser(row))
			p.Indent(func(p *output.Layout) { p.Document(transactionDiff(row)) })
		}
	})
	return p.Err()
}

func transactionDiff(row resource.Object) planmodel.RecordDiff {
	before, after := row.Obj("old_data"), row.Obj("new_data")
	ref := resource.RecordRef{Type: row.Str("obj_class"), GrampsID: cmp.Or(after.Str("gramps_id"), before.Str("gramps_id"))}
	diff := planmodel.RecordDiff{RecordRef: ref, Action: actionText(row.Str("trans_type"))}
	if before != nil && after != nil {
		diff.Changes = resource.Changes(before, after)
	}
	return diff
}

func changeCounts(rows []resource.Object) string {
	counts := map[string]int{}
	for _, row := range rows {
		counts[strings.TrimSpace(actionText(row.Str("trans_type"))+" "+row.Str("obj_class"))]++
	}
	parts := make([]string, 0, len(counts))
	for _, key := range slices.Sorted(maps.Keys(counts)) {
		label := key
		if counts[key] > 1 {
			label = fmt.Sprintf("%s ×%d", key, counts[key])
		}
		parts = append(parts, label)
	}
	return strings.Join(parts, ", ")
}

func actionText(code string) string {
	switch code {
	case "0":
		return "added"
	case "1":
		return "updated"
	case "2":
		return "deleted"
	}
	return "unknown change"
}

func transactionTime(entry resource.Object) string {
	if value := entry.Str("timestamp"); value != "" {
		if seconds, err := strconv.ParseFloat(value, 64); err == nil {
			return time.Unix(int64(seconds), 0).UTC().Format(time.DateTime)
		}
		return value
	}
	return ""
}

func transactionUser(entry resource.Object) string {
	connection := entry.Obj("connection")
	return connection.Obj("user").Str("name")
}
