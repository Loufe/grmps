package media

import (
	"context"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// pendingMediaUploadSteps uses resolved owners and the actual resume handle.
// For a new original, the placeholder represents the server's empty metadata
// (gramps-web-api v3.26.1 api/resources/media.py:96-106); its filename attribute
// always requires the metadata PUT after the upload's initial creation.
func pendingMediaUploadSteps(o UploadOptions, plan mediaUploadPlan) ([]write.Step, error) {
	before := plan.before
	if before == nil {
		before = resource.Object{"handle": plan.handle}
	}
	return mediaWorkflowSteps(before, o, plan.citations, plan.links)
}

// checkMediaUploadPlan checks the complete workflow before uploading anything.
// Creation and metadata are separate native calls; several attachment paths
// on the same resolved owner are one pending update. A completed resume has
// no creation and omits all metadata and owner no-ops. The returned Change
// counts the steps and the upload of a new original.
func checkMediaUploadPlan(ctx context.Context, session *write.Session, o UploadOptions, plan mediaUploadPlan) (write.Change, error) {
	steps, err := pendingMediaUploadSteps(o, plan)
	if err != nil {
		return write.Change{}, err
	}
	upload := 0
	if plan.before == nil {
		upload = 1
	}
	change, err := session.DeclareSteps(ctx, steps, upload)
	if err != nil {
		return write.Change{}, err
	}
	return change, write.CheckPersonWriteSteps(ctx, session.Client(), steps)
}
