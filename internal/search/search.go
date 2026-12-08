// Package search defines the result types of a search and the provider interface its retrieval arms fill.
package search

import "context"

// SearchArm is one retrieval arm of a search.
type SearchArm string

// The arms a search can have.
const (
	ArmFTS      SearchArm = "fts"
	ArmSemantic SearchArm = "semantic"
	ArmEros     SearchArm = "eros"
)

// SearchHit is one ranked hit.
type SearchHit struct {
	ID      string      `json:"id"`
	Snippet string      `json:"snippet"`
	Score   float64     `json:"score"`
	Arms    []SearchArm `json:"arms"`
}

// SearchResponse is a search's answer: the hits, the arms asked and the arms
// that were dark.
type SearchResponse struct {
	Hits        []SearchHit `json:"hits"`
	ArmsQueried []SearchArm `json:"arms_queried"`
	ArmsDark    []SearchArm `json:"arms_dark"`
}

// Mention is one mention (linked or an unlinked candidate).
type Mention struct {
	ID      string `json:"id"`
	Snippet string `json:"snippet"`
}

// MentionsResponse is the mentions answer: true linked mentions and unlinked
// candidates.
type MentionsResponse struct {
	Linked   []Mention `json:"linked"`
	Unlinked []Mention `json:"unlinked"`
}

// SearchProvider is the seam the verbs consume: any backend can implement it.
// k zero is the provider's default.
type SearchProvider interface {
	Search(ctx context.Context, query, scope string, k int) (SearchResponse, error)
}
