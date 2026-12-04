package desktop

import (
	"context"
	"os"
	"slices"

	"git.notusmi.com/rob/calliope/internal/notes"
)

// TagList is every distinct inline tag of the working tree with its carrier
// count.
type TagList struct {
	Tags []notes.TagCount `json:"tags"`
}

// TaggedNodes is the nodes carrying one tag.
type TaggedNodes struct {
	Tag     string   `json:"tag"`
	NodeIDs []string `json:"node_ids"`
}

type tagIndex struct {
	tags  []notes.TagCount
	byTag map[string][]string
}

// readTags walks the working tree and reads the inline tags of every body: the
// tags are computed, not mirrored.
func (s *Store) readTags() tagIndex {
	byTag := map[string][]string{}
	for _, abs := range walkTree(s.root) {
		raw, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		nodeID := nodeIDOf(s.root, abs)
		for _, tag := range notes.ExtractInlineTags(string(raw)) {
			byTag[tag] = append(byTag[tag], nodeID)
		}
	}
	tags := make([]notes.TagCount, 0, len(byTag))
	for tag, ids := range byTag {
		tags = append(tags, notes.TagCount{Tag: tag, Count: len(ids)})
	}
	slices.SortFunc(tags, func(a, b notes.TagCount) int { return notes.Collate(a.Tag, b.Tag) })
	return tagIndex{tags: tags, byTag: byTag}
}

// ListTags is every tag of the working tree.
func (s *Store) ListTags(context.Context) (TagList, error) {
	return TagList{Tags: s.readTags().tags}, nil
}

// ListByTag is the nodes carrying tag, normalised.
func (s *Store) ListByTag(_ context.Context, tag string) (TaggedNodes, error) {
	norm := notes.NormalizeTag(tag)
	ids := s.readTags().byTag[norm]
	if ids == nil {
		ids = []string{}
	}
	return TaggedNodes{Tag: norm, NodeIDs: ids}, nil
}
