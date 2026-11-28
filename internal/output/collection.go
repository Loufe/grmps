package output

import "github.com/Loufe/grmps/internal/resource"

// Collection keeps completeness visible in machine-readable command output: a listing of one page, or of every page when Page is null.
type Collection struct {
	resource.Listing[resource.Object]
	Page     *int `json:"page"`
	PageSize int  `json:"page_size"`
	NextPage *int `json:"next_page"`
}
