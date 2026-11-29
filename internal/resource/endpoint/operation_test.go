package endpoint

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
)

func TestRefuseRawOperationNamesTypedReplacements(t *testing.T) {
	for path, command := range map[string]string{"/api/transactions/": "grmps sync", "/nested/api/transactions": "grmps sync", "/api/./transactions//": "grmps sync", "/api/objects/delete/": "TYPE delete", "/api/objects/delete-by-handle/": "TYPE delete", "/api/objects/edit-by-handle/": "TYPE edit", "/api/backups/restore": "grmps tree restore", "/api/backups/b1/restore": "grmps tree restore", "/api/transactions/history/42/undo": "grmps history undo", "/nested/api/transactions/history/42/undo": "grmps history undo", "/api/trees/one/repair": "grmps tree repair", "/api/./trees/one/repair/": "grmps tree repair", "/api/trees/-/migrate": "grmps tree migrate", "/api/media/archive/upload/zip": "grmps media import-archive", "/api/importers/gramps/file": "grmps import file", "/api/importers/gramps/file?dry_run=true": "grmps import file", "/api/importers/ged/file/restore?dry_run=false": "Gramps XML"} {
		u, _ := url.Parse(path)
		err := RefuseRawOperation("post", u)
		var domain *fault.Error
		if !errors.As(err, &domain) || domain.Code != fault.InvalidInputCode || !strings.Contains(err.Error(), command) {
			t.Fatal("bypassing route was not refused", path, err)
		}
	}
	for _, path := range []string{"/api/transactions/history/", "/api/transactions/history/42", "/api/objects/", "/api/objects/delete/extra", "/api/people/", "/api/media/archive/", "/api/media/m/ocr", "/api/reports/summary/file", "/api/exporters/ged/file", "/api/trees/-/verify", "/api/trees/one/repair/extra", "/api/importers/gramps/file/unknown", "/api/backups/", "/api/backups/b1/restore/extra"} {
		u, _ := url.Parse(path)
		if err := RefuseRawOperation("POST", u); err != nil {
			t.Fatal("typed route refused", path, err)
		}
	}
	u, _ := url.Parse("/api/transactions/")
	if RefuseRawOperation("GET", u) != nil {
		t.Fatal("read refused")
	}
}
