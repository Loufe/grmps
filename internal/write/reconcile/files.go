package reconcile

import (
	"os"
	"path/filepath"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/planmodel"
)

type ApplyOptions struct {
	Limits           planmodel.PlanLimits
	BatchSize        int
	StagingDirectory string
	files            planFiles
}

// planFiles carries one apply's local file settings: where originals are
// staged, the encoded plan body, and a testable plan writer and size limit
// (zero is the limit Load reads). A failed save is safe: pending writes are
// reread on resume and uploads and merges save their intent before dispatch.
type planFiles struct {
	stagingDirectory string
	body             *encodedBody
	save             func(path string, data []byte) error
	limit            int
}

// encodedBody keeps one apply's encoded plan body, so each checkpoint encodes
// only the progress. The body is reused while its binding and provenance are
// the ones it was encoded from.
type encodedBody struct {
	server, tree string
	provenance   *planmodel.ImportProvenance
	data         []byte
}

func (files planFiles) encodeBody(plan planmodel.Reconciliation) ([]byte, error) {
	cache := files.body
	if cache != nil && cache.data != nil && cache.server == plan.Server && cache.tree == plan.Tree && cache.provenance == plan.Provenance {
		return cache.data, nil
	}
	data, err := planmodel.EncodeBody(plan.ReconciliationBody)
	if err == nil && cache != nil {
		*cache = encodedBody{server: plan.Server, tree: plan.Tree, provenance: plan.Provenance, data: data}
	}
	return data, err
}

func (files planFiles) write(path string, data []byte) error {
	if files.save != nil {
		return files.save(path, data)
	}
	return atomicfile.Replace(path, atomicfile.Bytes(data))
}

func canonicalReconciliationPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(absolute); os.IsNotExist(err) {
		return absolute, nil
	} else if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(absolute)
}
