package endpoint

import (
	"context"
	"errors"
	"slices"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

const SyncTokenPath = "users/-/access-tokens/sync/tokens/"

// SyncTokenInfo deliberately excludes the one-time secret and unfamiliar fields.
type SyncTokenInfo struct {
	ID         int64   `json:"id"`
	Label      string  `json:"label"`
	CreatedAt  string  `json:"created_at"`
	LastUsedAt *string `json:"last_used_at"`
}

func SyncTokens(ctx context.Context, client *gramps.Client) ([]SyncTokenInfo, error) {
	response, err := client.Do(ctx, gramps.Request{Method: "GET", Path: SyncTokenPath, RedactResponse: true})
	if err != nil {
		return nil, CredentialRequestError(err)
	}
	tokens, err := resource.DecodeJSON[[]SyncTokenInfo](response.Body, "server returned an invalid sync token list")
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	for _, token := range tokens {
		// Labels other clients chose are shown as stored, whatever they hold.
		if token.ID <= 0 || seen[token.ID] || token.CreatedAt == "" {
			return nil, errors.New("server returned invalid sync token metadata")
		}
		seen[token.ID] = true
	}
	slices.SortFunc(tokens, func(a, b SyncTokenInfo) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return tokens, nil
}

// StableSyncTokens excludes usage timestamps, which can change as other devices
// exchange their own credentials without changing the reviewed token selection.
func StableSyncTokens(tokens []SyncTokenInfo) []SyncTokenInfo {
	stable := slices.Clone(tokens)
	for i := range stable {
		stable[i].LastUsedAt = nil
	}
	return stable
}
