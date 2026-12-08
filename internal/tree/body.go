package tree

import (
	"context"

	"git.notusmi.com/rob/calliope/internal/ordkey"
)

// Section is the wire shape of a block: the slot is the id, the position the
// order key.
type Section struct {
	// ID is the section's placement id, not a content hash: two sections with
	// identical prose are still two distinct ids.
	ID string `json:"id"`
	// Text is the section's prose.
	Text string `json:"text"`
	// OrderKey is the fractional sort key. Sections render in ascending order,
	// compared as raw bytes, never numerically.
	OrderKey string `json:"order_key"`
}

// SectionInput is an incoming section on a coarse save. Position is conveyed by
// array order: the caller hands the sections in display order and the save
// mints the keys.
type SectionInput struct {
	Text string `json:"text"`
}

// NoteBodies is the note-grain body surface the note verbs and the inline-tag
// reconcile take.
type NoteBodies interface {
	ReadBody(ctx context.Context, nodeID string) ([]Section, error)
	SaveBody(ctx context.Context, nodeID string, sections []SectionInput) error
}

// SectionsOf maps blocks to sections. A dangling block reads as empty prose
// here: read_container reports the dangling flag, and a body still has to
// assemble.
func SectionsOf(blocks []Block) []Section {
	out := make([]Section, 0, len(blocks))
	for _, b := range blocks {
		text := ""
		if b.Text != nil {
			text = *b.Text
		}
		out = append(out, Section{ID: b.Slot, Text: text, OrderKey: b.Position})
	}

	return out
}

// BodyDiffOps is the coarse-save diff: it reconciles blocks as they stand to
// sections as wanted, positionally. The shared prefix updates in place (a
// byte-identical update nets out inside the write), extras append after the
// tail and surplus slots are removed. Slot identity survives an edit, which
// keeps a block address stable across a save. A dangling surplus slot has no
// blob to name in a remove op and is left for the census.
func BodyDiffOps(blocks []Block, sections []SectionInput) []Op {
	shared := min(len(blocks), len(sections))
	kept := blocks[:shared]
	ops := bodyUpdateOps(kept, sections[:shared])
	extras := sections[shared:]
	var tail *string
	if len(kept) > 0 {
		tail = &kept[len(kept)-1].Position
	}
	var addKeys []string
	if minted, ok := ordkey.MintRun(tail, nil, len(extras)); ok {
		addKeys = minted
	} else {
		keys := ordkey.Sequence(shared + len(extras))
		for idx, held := range blocks[:shared] {
			if held.Position == keys[idx] {
				continue
			}
			ops = append(
				ops,
				Op{Kind: KindReorder, Slot: held.Slot, OldPosition: held.Position, Position: keys[idx], Guard: true},
			)
		}
		addKeys = keys[shared:]
	}
	for i, extra := range extras {
		ops = append(ops, Op{Kind: KindAdd, Text: extra.Text, Position: addKeys[i]})
	}
	for _, gone := range blocks[shared:] {
		if gone.BlobID == nil {
			continue
		}
		ops = append(ops, Op{Kind: KindRemove, Slot: gone.Slot, Position: gone.Position, BlobID: *gone.BlobID})
	}

	return ops
}

func bodyUpdateOps(blocks []Block, sections []SectionInput) []Op {
	ops := []Op{}
	for pos, cur := range blocks {
		curText := ""
		if cur.Text != nil {
			curText = *cur.Text
		}
		if curText == sections[pos].Text {
			continue
		}
		oldBlob := ""
		if cur.BlobID != nil {
			oldBlob = *cur.BlobID
		}
		ops = append(ops, Op{Kind: KindUpdate, Slot: cur.Slot, OldBlobID: oldBlob, Text: sections[pos].Text})
	}

	return ops
}

// ReadContainerBody is a container's body as sections: the tree read,
// wire-shaped.
func ReadContainerBody(ctx context.Context, facet *Facet, container string) ([]Section, error) {
	read, err := ReadContainer(ctx, facet, container, ReadOpts{})
	if err != nil {
		return nil, err
	}

	return SectionsOf(read.Blocks), nil
}

// SaveContainerBody coarse-saves a container's body: it reads the tree, diffs
// and writes once. A save that diffs to nothing opens no transaction.
func SaveContainerBody(
	ctx context.Context,
	facet *Facet,
	container string,
	sections []SectionInput,
	tenant string,
) error {
	read, err := ReadContainer(ctx, facet, container, ReadOpts{})
	if err != nil {
		return err
	}
	ops := BodyDiffOps(read.Blocks, sections)
	if len(ops) == 0 {
		return nil
	}
	_, err = WriteContainer(ctx, facet, container, ops, tenant)

	return err
}

// Bodies is the NoteBodies surface over a container facet: what the note verbs
// are handed in place of a body client.
type Bodies struct {
	facet  *Facet
	tenant string
}

// NewBodies is the NoteBodies of facet, saving in tenant, or in DefaultTenant
// when tenant is empty.
func NewBodies(facet *Facet, tenant string) *Bodies {
	return &Bodies{facet: facet, tenant: tenantOrDefault(tenant)}
}

// ReadBody reads a container's body.
func (b *Bodies) ReadBody(ctx context.Context, nodeID string) ([]Section, error) {
	return ReadContainerBody(ctx, b.facet, nodeID)
}

// SaveBody coarse-saves a container's body.
func (b *Bodies) SaveBody(ctx context.Context, nodeID string, sections []SectionInput) error {
	return SaveContainerBody(ctx, b.facet, nodeID, sections, b.tenant)
}

var _ NoteBodies = (*Bodies)(nil)
