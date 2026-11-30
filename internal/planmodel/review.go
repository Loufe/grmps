package planmodel

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
)

// Hash identifies reviewed content by its canonical digest, which does not depend on the Go types holding it (see resource.Digest).
func Hash(value any) (string, error) {
	return resource.Digest(value)
}

// SavedHash is the lowercase hex SHA-256 of a saved format's Encode bytes, trailing newline included. Import receipts and native fences store it, so it keeps the value those files were written with: unlike Hash, it follows the format's field order.
func SavedHash(value any) (string, error) {
	body, err := resource.Encode(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

// ValidateReviewHash checks the form of an --expect value before any request.
func ValidateReviewHash(expect string) error {
	if expect == "" {
		return nil
	}
	if data, err := hex.DecodeString(expect); err != nil || len(data) != sha256.Size {
		return fault.InvalidInput(errors.New("--expect needs the 64-character review_hash from --dry-run"))
	}
	return nil
}

// ValidateExpectedReview rejects unconfirmed applies before preparing a plan.
func ValidateExpectedReview(expect string, dryRun bool) error {
	if !dryRun && expect == "" {
		return fault.InvalidInput(errors.New("apply requires --expect review_hash from --dry-run; no write sent"))
	}
	return ValidateReviewHash(expect)
}
