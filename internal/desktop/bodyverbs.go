package desktop

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"git.notusmi.com/rob/calliope/internal/tree"
)

// SectionsResult is the answer of read_body.
type SectionsResult struct {
	Sections []tree.Section `json:"sections"`
}

// WriteBodyResult is the answer of write_body.
type WriteBodyResult struct {
	OK    bool `json:"ok"`
	Count int  `json:"count"`
}

// RevisionsResult is the answer of read_body_revisions: the body's write-events,
// newest first.
type RevisionsResult struct {
	Revisions []RevisionMeta `json:"revisions"`
}

// RevisionBodyResult is the answer of read_body_at: the body as of a
// write-event.
type RevisionBodyResult struct {
	Revision string         `json:"revision"`
	Sections []tree.Section `json:"sections"`
}

// WireSectionOp is one apply_section_ops op as it rides the wire: snake_case
// inputs, the tool convention.
type WireSectionOp struct {
	Op        string  `json:"op"`
	SectionID *string `json:"section_id"`
	Text      *string `json:"text"`
	OrderKey  *string `json:"order_key"`
}

// CompoundReference is the compound form of a reference: a wikilink and the
// address that resolves it.
type CompoundReference struct {
	Compound    string `json:"compound"`
	Wikilink    string `json:"wikilink"`
	ID          string `json:"id"`
	Title       string `json:"title"`
	AddressForm string `json:"address_form,omitempty"`
}

// ReadBody is read_body: the node's sections sorted by order key; a node with
// no body answers none.
func ReadBody(ctx context.Context, client tree.NoteBodies, nodeID string) (SectionsResult, error) {
	sections, err := client.ReadBody(ctx, nodeID)
	if err != nil {
		return SectionsResult{}, fmt.Errorf("%w", err)
	}

	return SectionsResult{Sections: sections}, nil
}

// WriteBody is write_body: the coarse save that replaces the whole body with
// sections, in display order.
func WriteBody(
	ctx context.Context,
	client tree.NoteBodies,
	nodeID string,
	sections []tree.SectionInput,
) (WriteBodyResult, error) {
	err := client.SaveBody(ctx, nodeID, sections)
	if err != nil {
		return WriteBodyResult{}, fmt.Errorf("%w", err)
	}

	return WriteBodyResult{OK: true, Count: len(sections)}, nil
}

// OpFieldError is a wire op that lacks a field its kind needs.
type OpFieldError struct {
	Index int
	Op    string
	Field string
}

func (e *OpFieldError) Error() string {
	return "apply_section_ops: op[" + strconv.Itoa(e.Index) + "] (" + e.Op + ") is missing " + e.Field + "."
}

// DecodeSectionOps narrows wire ops to SectionOps, naming the first missing
// field. An op that is not add, update or delete is a reorder.
func DecodeSectionOps(wire []WireSectionOp) ([]SectionOp, error) {
	out := make([]SectionOp, len(wire))
	for idx, wireSectionOp := range wire {
		sectionOp, field := decodeSectionOp(wireSectionOp)
		if field != "" {
			return nil, &OpFieldError{Index: idx, Op: wireSectionOp.Op, Field: field}
		}
		out[idx] = sectionOp
	}

	return out, nil
}

const (
	fieldOrderKey  = "order_key"
	fieldSectionID = "section_id"
)

// decodeSectionOp narrows one wire op; the second answer names its first
// missing field, or is empty.
func decodeSectionOp(wire WireSectionOp) (SectionOp, string) {
	kind := wire.Op
	if kind != OpAdd && kind != OpUpdate && kind != OpDelete {
		kind = OpReorder
	}
	for _, field := range opFields(kind) {
		if !hasWireField(wire, field) {
			return SectionOp{}, field
		}
	}
	sectionOp := SectionOp{Op: kind, OrderKey: wire.OrderKey}
	if kind == OpAdd || kind == OpUpdate {
		sectionOp.Text = *wire.Text
	}
	if kind != OpAdd {
		sectionOp.SectionID = *wire.SectionID
	}

	return sectionOp, ""
}

// opFields are the fields an op of kind must carry, in the order they are
// checked.
func opFields(kind string) []string {
	switch kind {
	case OpAdd:
		return []string{text2, fieldOrderKey}
	case OpUpdate:
		return []string{fieldSectionID, text2}
	case OpDelete:
		return []string{fieldSectionID}
	}

	return []string{fieldSectionID, fieldOrderKey}
}

func hasWireField(wire WireSectionOp, field string) bool {
	switch field {
	case text2:
		return wire.Text != nil
	case fieldOrderKey:
		return wire.OrderKey != nil
	}

	return wire.SectionID != nil
}

// ApplySectionOps is apply_section_ops: the block-grain transactional write.
func ApplySectionOps(ctx context.Context, client BodyClient, nodeID string, ops []WireSectionOp) (ApplyResult, error) {
	decoded, err := DecodeSectionOps(ops)
	if err != nil {
		return ApplyResult{}, err
	}

	res, err := client.ApplySectionOps(ctx, nodeID, decoded)
	if err != nil {
		return res, fmt.Errorf("%w", err)
	}

	return res, nil
}

// ReadBodyRevisions is read_body_revisions: the body's stored write-events,
// newest first. limit nil is DefaultRevisionLimit.
func ReadBodyRevisions(ctx context.Context, client BodyClient, nodeID string, limit *int) (RevisionsResult, error) {
	n := DefaultRevisionLimit
	if limit != nil {
		n = *limit
	}
	revisions, err := client.ReadRevisions(ctx, nodeID, n)
	if err != nil {
		return RevisionsResult{}, fmt.Errorf("desktop.BodyClient.ReadRevisions: %w", err)
	}

	return RevisionsResult{Revisions: revisions}, nil
}

// ReadBodyAt is read_body_at: the body reconstructed as of a write-event.
func ReadBodyAt(ctx context.Context, client BodyClient, nodeID, revision string) (RevisionBodyResult, error) {
	sections, err := client.ReadRevisionAt(ctx, nodeID, revision)
	if err != nil {
		return RevisionBodyResult{}, fmt.Errorf("desktop.BodyClient.ReadRevisionAt: %w", err)
	}

	return RevisionBodyResult{Revision: revision, Sections: sections}, nil
}

var lineBreaks = regexp.MustCompile(`[\r\n]+`)

// FormatCompoundReference is the one formatter of the compound form. Line
// breaks are stripped from the title, since a multi-line wikilink is never
// valid; everything else is emitted verbatim, because the id half carries
// resolution: an odd title degrades recognition, never addressability.
func FormatCompoundReference(title, id string) CompoundReference {
	clean := strings.TrimSpace(lineBreaks.ReplaceAllString(title, " "))
	wikilink := "[[" + clean + "]]"

	return CompoundReference{Compound: wikilink + " (" + id + ")", Wikilink: wikilink, ID: id, Title: clean}
}
