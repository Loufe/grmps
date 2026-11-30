package resource

import (
	"context"
	"net/url"

	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
)

// MediaOriginalDigest streams the unchanged native original, never a thumbnail.
func MediaOriginalDigest(ctx context.Context, client *gramps.Client, handle string) (fileinput.FileDigest, error) {
	digest := fileinput.NewDigestWriter()
	if _, err := client.Do(ctx, gramps.Request{Method: "GET", Path: "media/" + url.PathEscape(handle) + "/file", Into: digest}); err != nil {
		return fileinput.FileDigest{}, err
	}
	return digest.Digest(), nil
}
