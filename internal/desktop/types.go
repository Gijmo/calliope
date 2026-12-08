package desktop

import (
	"context"

	"git.notusmi.com/rob/calliope/internal/tree"
)

// The ops of a section batch.
const (
	OpAdd     = "add"
	OpUpdate  = "update"
	OpDelete  = "delete"
	OpReorder = "reorder"
)

// SectionOp is one block-grain op of an apply. Which fields it reads depends
// on Op: add reads Text and OrderKey, update reads SectionID and Text and an
// optional OrderKey, delete reads SectionID, reorder reads SectionID and
// OrderKey.
type SectionOp struct {
	Op        string
	SectionID string
	Text      string
	OrderKey  *string
}

// AppliedOp is one op's result, aligned to the ops: the section's placement id
// and order key after the apply (for a delete, the removed id and its last
// key).
type AppliedOp struct {
	ID       string `json:"id"`
	OrderKey string `json:"order_key"`
}

// ApplyResult is the full body after an apply plus the per-op alignment.
type ApplyResult struct {
	Sections []tree.Section `json:"sections"`
	Applied  []AppliedOp    `json:"applied"`
}

// RevisionMeta is one write-event in a body's history.
type RevisionMeta struct {
	Revision    string `json:"revision"`
	Kind        string `json:"kind"`
	AuthoredBy  string `json:"authored_by"`
	KafkaOffset *int64 `json:"kafka_offset"`
	Sections    int    `json:"sections"`
}

// DefaultRevisionLimit is how many revisions a read lists when the caller names
// no limit.
const DefaultRevisionLimit = 50

// BodyClient is the desktop body transport: what the local engine store
// implements and the sidecar's path-addressed verbs call.
type BodyClient interface {
	tree.NoteBodies
	// EditSection replaces the prose of one section and leaves the rest alone.
	EditSection(ctx context.Context, nodeID, sectionID, text string) (tree.Section, error)
	// ApplySectionOps applies the batch, all ops or none; an op naming a section
	// the node does not hold refuses the batch as stale_section.
	ApplySectionOps(ctx context.Context, nodeID string, ops []SectionOp) (ApplyResult, error)
	// ReadRevisions is the body's write-events, newest first, at most limit of
	// them.
	ReadRevisions(ctx context.Context, nodeID string, limit int) ([]RevisionMeta, error)
	// ReadRevisionAt is the body as it stood at a revision; one that predates
	// the body, or is not a revision, reads as empty.
	ReadRevisionAt(ctx context.Context, nodeID, revision string) ([]tree.Section, error)
	// HasBody is the block count of every node that has a body; a node with none
	// counts 0.
	HasBody(ctx context.Context, nodeIDs []string) (map[string]int, error)
}

// Refusal codes. The sidecar maps a code to an HTTP status.
const (
	CodeInvalidPath       = "invalid_path"
	CodeUnsupportedFile   = "unsupported_file"
	CodeUnsupportedVerb   = "unsupported_verb"
	CodeBadRequest        = "bad_request"
	CodeStaleSection      = "stale_section"
	CodeAmbiguousIdentity = "ambiguous_identity"
	CodeStoreError        = "store_error"
)

// RefusalError is a structured refusal; its text is the code, a colon and the
// detail.
type RefusalError struct {
	Code   string
	Detail string
}

func (r *RefusalError) Error() string { return r.Code + ": " + r.Detail }

func refuse(code, detail string) error { return &RefusalError{Code: code, Detail: detail} }
