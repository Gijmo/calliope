package tree

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

// BlockRef is the origin a placement resolves through.
type BlockRef struct {
	Slot string `json:"slot"`
	// Container is the container holding the origin, at head reads; empty when
	// none does or the read is as-of.
	Container string `json:"container,omitempty"`
}

// Block is one assembled block.
type Block struct {
	Slot     string
	Position string
	BlobID   *string
	// Text is the prose, or nil when dangling: the blob absent or the content
	// fact missing.
	Text     *string
	Dangling bool
	// Facts is the slot's metadata, non-nil only on a facts read.
	Facts []BlockFact
	// Ref is non-nil only on a placement: the origin slot it resolves through.
	// BlobID and Text are then the origin's, and an orphaned placement is
	// dangling with Ref kept.
	Ref *BlockRef
	// Placements is non-nil only on a placements read: the slots placing this
	// one.
	Placements []Placement
}

// MarshalJSON is the wire shape: blob_id and text are null when dangling, and
// facts and placements are present, even empty, exactly when the read asked.
func (b Block) MarshalJSON() ([]byte, error) {
	type wire struct {
		Slot       string       `json:"slot"`
		Position   string       `json:"position"`
		BlobID     *string      `json:"blob_id"`
		Text       *string      `json:"text"`
		Dangling   bool         `json:"dangling"`
		Facts      *[]BlockFact `json:"facts,omitempty"`
		Ref        *BlockRef    `json:"ref,omitempty"`
		Placements *[]Placement `json:"placements,omitempty"`
	}
	writer := wire{Slot: b.Slot, Position: b.Position, BlobID: b.BlobID, Text: b.Text, Dangling: b.Dangling, Ref: b.Ref}
	if b.Facts != nil {
		writer.Facts = &b.Facts
	}
	if b.Placements != nil {
		writer.Placements = &b.Placements
	}

	return marshalWire(writer)
}

func marshalWire(v any) ([]byte, error) {
	out, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal %T: %w", v, err)
	}

	return out, nil
}

// ReadOpts shapes a container read.
type ReadOpts struct {
	// AsOfTx reads at a past transaction instead of head.
	AsOfTx *int64
	// Facts adds each slot's metadata facts.
	Facts bool
	// Placements adds each block's placements reverse index.
	Placements bool
}

// ReadResult is a container read.
type ReadResult struct {
	Blocks []Block `json:"blocks"`
	// AsOfTx is echoed when this was an as-of read.
	AsOfTx *int64 `json:"as_of_tx,omitempty"`
}

func refBlock(ref string, homes map[string]string) *BlockRef {
	if ref == "" {
		return nil
	}

	return &BlockRef{Slot: ref, Container: homes[ref]}
}

// assemble joins slots and blobs into ordered blocks with dangling surfaced.
func assemble(ctx context.Context, facet *Facet, slots []Slot, homes map[string]string) ([]Block, error) {
	ids := []string{}
	for _, s := range slots {
		if s.BlobID != nil {
			ids = append(ids, *s.BlobID)
		}
	}
	texts, err := facet.Blobs.GetTexts(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("blobs.ProseStore.GetTexts: %w", err)
	}
	blocks := make([]Block, 0, len(slots))
	for _, slot := range slots {
		var text *string
		if slot.BlobID != nil {
			if t, ok := texts[*slot.BlobID]; ok {
				text = &t
			}
		}
		blocks = append(blocks, Block{
			Slot: slot.Slot, Position: slot.Position, BlobID: slot.BlobID, Text: text,
			Dangling: text == nil, Facts: slot.Facts, Ref: refBlock(slot.Ref, homes),
		})
	}

	return blocks, nil
}

// cell is one slot's tree cells off its quads: position hash, own blob, origin.
type cell struct {
	positionHash string
	blobID       *string
	ref          string
}

// cellsOf folds slot quads into cells; onPosition sees every position hash.
func cellsOf(rows []chaosdial.QuadRow, onPosition func(hash string)) map[string]*cell {
	positionHash := chaosdial.ScopeHash(PredPosition)
	contentHash := chaosdial.ScopeHash(PredContent)
	refHash := chaosdial.ScopeHash(PredRef)
	perSlot := map[string]*cell{}
	for _, row := range rows {
		client := perSlot[row.S]
		if client == nil {
			client = &cell{}
			perSlot[row.S] = client
		}
		isBlob := strings.HasPrefix(row.O, blobPrefix)
		switch {
		case row.P == positionHash && !isBlob:
			client.positionHash = row.O
			onPosition(row.O)
		case row.P == contentHash && isBlob:
			blobText := strings.TrimPrefix(row.O, blobPrefix)
			client.blobID = &blobText
		case row.P == refHash && !isBlob:
			client.ref = row.O
		}
	}

	return perSlot
}

// slotOf shapes one slot off its cell, resolving the position through values.
func slotOf(slot string, client *cell, values map[string]string, facts map[string][]BlockFact) Slot {
	position := danglingPrefix + slot
	if client != nil && client.positionHash != "" {
		if v, ok := values[client.positionHash]; ok {
			position = v
		}
	}
	out := Slot{Slot: slot, Position: position}
	if client != nil {
		out.BlobID, out.Ref = client.blobID, client.ref
	}
	if facts != nil {
		out.Facts = facts[slot]
		if out.Facts == nil {
			out.Facts = []BlockFact{}
		}
	}

	return out
}

// treeAt is the as-of tree resolution: quads at a past transaction, positions
// resolved back to values. Members later removed are present here, which is the
// point.
func treeAt(ctx context.Context, dial chaosdial.Dial, container string, asOfTx int64, withFacts bool) ([]Slot, error) {
	memberRows, err := dial.QuadsFrom(ctx, []string{container}, &asOfTx, []string{PredMember}, "")
	if err != nil {
		return nil, fmt.Errorf("chaosdial.Dial.QuadsFrom: %w", err)
	}
	slots := nonBlobObjects(memberRows)
	if len(slots) == 0 {
		return []Slot{}, nil
	}
	preds := []string{PredPosition, PredContent, PredRef}
	if withFacts {
		preds = append(preds, SlotFactPredicates()...)
	}
	slotRows, err := dial.QuadsFrom(ctx, slots, &asOfTx, preds, "")
	if err != nil {
		return nil, fmt.Errorf("chaosdial.Dial.QuadsFrom: %w", err)
	}
	hashes := []string{}
	perSlot := cellsOf(slotRows, func(h string) { hashes = append(hashes, h) })
	var factsOf map[string][]BlockFact
	if withFacts {
		hashes = append(hashes, FactScalarHashes(slotRows)...)
	}
	values, err := dial.ResolveScalars(ctx, hashes)
	if err != nil {
		return nil, fmt.Errorf("chaosdial.Dial.ResolveScalars: %w", err)
	}
	if withFacts {
		factsOf = FactsFromQuads(slotRows, values)
	}
	out := make([]Slot, 0, len(slots))
	for _, slot := range slots {
		out = append(out, slotOf(slot, perSlot[slot], values, factsOf))
	}
	sortSlots(out)

	return out, nil
}

// ReadContainer reads a container at head, a cheap two-hop edges read, or as of
// a past transaction, quads and scalar resolution. Either way it is one batched
// blob fetch, ordered blocks and dangling surfaced.
func ReadContainer(ctx context.Context, facet *Facet, container string, opts ReadOpts) (ReadResult, error) {
	var raw []Slot
	var err error
	if opts.AsOfTx == nil {
		raw, err = ReadTree(ctx, facet.Dial, container, opts.Facts)
	} else {
		raw, err = treeAt(ctx, facet.Dial, container, *opts.AsOfTx, opts.Facts)
	}
	if err != nil {
		return ReadResult{}, err
	}
	slots, err := ResolvePlacements(ctx, facet.Dial, raw, opts.AsOfTx)
	if err != nil {
		return ReadResult{}, err
	}
	homes := map[string]string{}
	if opts.AsOfTx == nil {
		homes, err = originHomes(ctx, facet, slots)
		if err != nil {
			return ReadResult{}, err
		}
	}
	blocks, err := assemble(ctx, facet, slots, homes)
	if err != nil {
		return ReadResult{}, err
	}
	if opts.Placements {
		for i := range blocks {
			blocks[i].Placements, err = PlacementsOf(ctx, facet.Dial, blocks[i].Slot)
			if err != nil {
				return ReadResult{}, err
			}
		}
	}

	return ReadResult{Blocks: blocks, AsOfTx: opts.AsOfTx}, nil
}

// originHomes is the container of each placement's origin at head; a container
// holding no placement costs no calls.
func originHomes(ctx context.Context, facet *Facet, slots []Slot) (map[string]string, error) {
	origins := []string{}
	for _, s := range slots {
		if s.Ref != "" {
			origins = append(origins, s.Ref)
		}
	}
	if len(origins) == 0 {
		return map[string]string{}, nil
	}

	return ContainersOf(ctx, facet.Dial, origins)
}

// ContainerHistory is the container's history: every transaction that touched
// it or any slot it ever held (the door's log closure over tree_member),
// ascending, with authors. No revision table is consulted; the graph is the
// only source. A container holding placements also lists the transactions that
// touched their origins now placed: an edit through any placement, or at the
// origin, changed what this container reads.
func ContainerHistory(ctx context.Context, facet *Facet, container string) ([]chaosdial.HistoryEntry, error) {
	dial := facet.Dial
	own, err := dial.History(ctx, []string{container}, []string{PredMember}, "")
	if err != nil {
		return nil, fmt.Errorf("chaosdial.Dial.History: %w", err)
	}
	memberRows, err := dial.QuadsFrom(ctx, []string{container}, nil, []string{PredMember}, "")
	if err != nil {
		return nil, fmt.Errorf("chaosdial.Dial.QuadsFrom: %w", err)
	}
	members := nonBlobObjects(memberRows)
	if len(members) == 0 {
		return own, nil
	}
	origins, err := placementOrigins(ctx, dial, members)
	if err != nil {
		return nil, err
	}
	if len(origins) == 0 {
		return own, nil
	}
	theirs, err := dial.History(ctx, origins, []string{}, "")
	if err != nil {
		return nil, fmt.Errorf("chaosdial.Dial.History: %w", err)
	}
	all := slices.Clone(own)
	for _, h := range theirs {
		if !slices.ContainsFunc(all, func(e chaosdial.HistoryEntry) bool { return e.Tx == h.Tx }) {
			all = append(all, h)
		}
	}
	slices.SortStableFunc(all, func(a, b chaosdial.HistoryEntry) int { return int(a.Tx - b.Tx) })

	return all, nil
}

func placementOrigins(ctx context.Context, dial chaosdial.Dial, members []string) ([]string, error) {
	refRows, err := dial.QuadsFrom(ctx, members, nil, []string{PredRef}, "")
	if err != nil {
		return nil, fmt.Errorf("chaosdial.Dial.QuadsFrom: %w", err)
	}
	refHash := chaosdial.ScopeHash(PredRef)
	origins := []string{}
	for _, r := range refRows {
		if r.P == refHash && !strings.HasPrefix(r.O, blobPrefix) && !slices.Contains(origins, r.O) {
			origins = append(origins, r.O)
		}
	}

	return origins, nil
}

func nonBlobObjects(rows []chaosdial.QuadRow) []string {
	out := []string{}
	for _, r := range rows {
		if !strings.HasPrefix(r.O, blobPrefix) {
			out = append(out, r.O)
		}
	}

	return out
}

// ReadContainersMax is the most containers one batch read takes.
const ReadContainersMax = 500

// BatchContainer is one container of a batch read.
type BatchContainer struct {
	Container string `json:"container"`
	// Revision is sha256 over the ordered slot:blobId pairs plus the
	// frontmatter.
	Revision    string  `json:"revision"`
	Frontmatter *string `json:"frontmatter"`
	Blocks      []Block `json:"blocks"`
}

// ReadContainersResult is a batch read.
type ReadContainersResult struct {
	Containers []BatchContainer `json:"containers"`
	// Missing is ids with no tree and no frontmatter on the graph.
	Missing []string `json:"missing"`
}

// appendNew appends v unless list holds it: the insertion-ordered set the batch
// resolves its scalars through.
func appendNew(list []string, v string) []string {
	if slices.Contains(list, v) {
		return list
	}

	return append(list, v)
}

// ContainerRevision is the revision of a container's head: it depends on
// structure and frontmatter only, never on whether the texts were fetched. JSON
// keeps the pairs and the frontmatter unambiguous.
func ContainerRevision(slots []Slot, frontmatter *string) string {
	pairs := make([]string, 0, len(slots))
	for _, s := range slots {
		blob := ""
		if s.BlobID != nil {
			blob = *s.BlobID
		}
		pairs = append(pairs, s.Slot+":"+blob)
	}
	sum := sha256.Sum256([]byte(revisionText(pairs, frontmatter)))

	return hex.EncodeToString(sum[:])
}

// revisionText is JSON.stringify of [pairs, frontmatter]: no markup escaping,
// and the line and paragraph separators raw.
func revisionText(pairs []string, frontmatter *string) string {
	quoted := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		quoted = append(quoted, chaosdial.JSONText(pair))
	}
	fm := "null"
	if frontmatter != nil {
		fm = chaosdial.JSONText(*frontmatter)
	}
	text := "[[" + strings.Join(quoted, ",") + "]," + fm + "]"

	return strings.NewReplacer("\\u2028", "\u2028", "\\u2029", "\u2029").Replace(text)
}

// BatchOpts shapes a batch read.
type BatchOpts struct {
	// Texts fetches the blob texts; without it text is nil and dangling is
	// only a missing content fact.
	Texts bool
	// Facts adds each slot's metadata facts.
	Facts bool
}

// ReadContainers reads many containers at head: one quads query for every
// container's members and frontmatter, one for every slot's position and
// content, one scalar resolution and, when texts, one batched blob lookup,
// never a loop over ReadContainer. Block order and dangling follow the single
// read exactly. An id with no members and no frontmatter is missing: an
// empty-but-existing container is indistinguishable from an unknown one on the
// tree, as with the single read's empty answer.
func ReadContainers(
	ctx context.Context,
	facet *Facet,
	containers []string,
	opts BatchOpts,
) (ReadContainersResult, error) {
	dial := facet.Dial
	memberRows, err := dial.QuadsFrom(ctx, containers, nil, []string{PredMember, PredFrontmatter}, "")
	if err != nil {
		return ReadContainersResult{}, fmt.Errorf("chaosdial.Dial.QuadsFrom: %w", err)
	}
	idx := indexBatchMembers(memberRows)
	slotRows, err := batchSlotRows(ctx, dial, idx, opts)
	if err != nil {
		return ReadContainersResult{}, err
	}
	perSlot, values, factsOf, err := batchValues(ctx, dial, idx, slotRows, opts)
	if err != nil {
		return ReadContainersResult{}, err
	}

	out := ReadContainersResult{Containers: []BatchContainer{}, Missing: []string{}}
	all := shapeBatch(containers, idx, perSlot, values, factsOf, &out)

	resolved, err := placeBatch(ctx, dial, all)
	if err != nil {
		return ReadContainersResult{}, err
	}
	homes, err := originHomes(ctx, facet, resolved)
	if err != nil {
		return ReadContainersResult{}, err
	}
	texts, err := batchTexts(ctx, facet, all, opts.Texts)
	if err != nil {
		return ReadContainersResult{}, err
	}
	for _, shaped := range all {
		out.Containers = append(out.Containers, batchContainerOf(shaped, texts, homes, opts.Texts))
	}

	return out, nil
}

func batchValues(
	ctx context.Context,
	dial chaosdial.Dial,
	idx batchMemberIndex,
	slotRows []chaosdial.QuadRow,
	opts BatchOpts,
) (map[string]*cell, map[string]string, map[string][]BlockFact, error) {
	scalars := idx.scalars
	perSlot := cellsOf(slotRows, func(h string) { scalars = appendNew(scalars, h) })
	if opts.Facts {
		for _, h := range FactScalarHashes(slotRows) {
			scalars = appendNew(scalars, h)
		}
	}
	values, err := dial.ResolveScalars(ctx, scalars)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("chaosdial.Dial.ResolveScalars: %w", err)
	}
	var factsOf map[string][]BlockFact
	if opts.Facts {
		factsOf = FactsFromQuads(slotRows, values)
	}

	return perSlot, values, factsOf, nil
}

func batchSlotRows(
	ctx context.Context,
	dial chaosdial.Dial,
	idx batchMemberIndex,
	opts BatchOpts,
) ([]chaosdial.QuadRow, error) {
	if len(idx.allSlots) == 0 {
		return []chaosdial.QuadRow{}, nil
	}
	preds := []string{PredPosition, PredContent, PredRef}
	if opts.Facts {
		preds = append(preds, SlotFactPredicates()...)
	}
	rows, err := dial.QuadsFrom(ctx, idx.allSlots, nil, preds, "")
	if err != nil {
		return nil, fmt.Errorf("chaosdial.Dial.QuadsFrom: %w", err)
	}

	return rows, nil
}

func shapeBatch(
	containers []string,
	idx batchMemberIndex,
	perSlot map[string]*cell,
	values map[string]string,
	factsOf map[string][]BlockFact,
	out *ReadContainersResult,
) []shapedContainer {
	all := []shapedContainer{}
	for _, container := range containers {
		members, hasMembers := idx.slotsOf[container]
		fmH, hasFM := idx.fmHashOf[container]
		if !hasMembers && !hasFM {
			out.Missing = append(out.Missing, container)

			continue
		}
		slots := make([]Slot, 0, len(members))
		for _, slot := range members {
			slots = append(slots, slotOf(slot, perSlot[slot], values, factsOf))
		}
		sortSlots(slots)
		var frontmatter *string
		if v, ok := values[fmH]; hasFM && ok {
			frontmatter = &v
		}
		all = append(all, shapedContainer{container: container, frontmatter: frontmatter, slots: slots})
	}

	return all
}

type shapedContainer struct {
	container   string
	frontmatter *string
	slots       []Slot
}

type batchMemberIndex struct {
	slotsOf  map[string][]string
	fmHashOf map[string]string
	scalars  []string
	allSlots []string
}

func indexBatchMembers(memberRows []chaosdial.QuadRow) batchMemberIndex {
	memberHash, fmHash := chaosdial.ScopeHash(PredMember), chaosdial.ScopeHash(PredFrontmatter)
	idx := batchMemberIndex{
		slotsOf:  map[string][]string{},
		fmHashOf: map[string]string{},
		scalars:  []string{},
		allSlots: []string{},
	}
	for _, quadRow := range memberRows {
		if strings.HasPrefix(quadRow.O, blobPrefix) {
			continue
		}
		switch quadRow.P {
		case memberHash:
			idx.slotsOf[quadRow.S] = append(idx.slotsOf[quadRow.S], quadRow.O)
			idx.allSlots = append(idx.allSlots, quadRow.O)
		case fmHash:
			idx.fmHashOf[quadRow.S] = quadRow.O
			idx.scalars = appendNew(idx.scalars, quadRow.O)
		}
	}

	return idx
}

func placeBatch(ctx context.Context, dial chaosdial.Dial, all []shapedContainer) ([]Slot, error) {
	flat := []Slot{}
	for _, c := range all {
		flat = append(flat, c.slots...)
	}
	resolved, err := ResolvePlacements(ctx, dial, flat, nil)
	if err != nil {
		return nil, err
	}
	bySlot := make(map[string]Slot, len(resolved))
	for _, s := range resolved {
		bySlot[s.Slot] = s
	}
	for i := range all {
		for j, s := range all[i].slots {
			if r, ok := bySlot[s.Slot]; ok {
				all[i].slots[j] = r
			}
		}
	}

	return resolved, nil
}

func batchTexts(ctx context.Context, facet *Facet, all []shapedContainer, wantTexts bool) (map[string]string, error) {
	ids := []string{}
	if wantTexts {
		for _, c := range all {
			for _, s := range c.slots {
				if s.BlobID != nil {
					ids = append(ids, *s.BlobID)
				}
			}
		}
	}
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	texts, err := facet.Blobs.GetTexts(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("blobs.ProseStore.GetTexts: %w", err)
	}

	return texts, nil
}

func batchContainerOf(
	shaped shapedContainer,
	texts map[string]string,
	homes map[string]string,
	wantTexts bool,
) BatchContainer {
	blocks := make([]Block, 0, len(shaped.slots))
	for _, slot := range shaped.slots {
		var text *string
		if wantTexts && slot.BlobID != nil {
			if t, ok := texts[*slot.BlobID]; ok {
				text = &t
			}
		}
		blocks = append(blocks, Block{
			Slot: slot.Slot, Position: slot.Position, BlobID: slot.BlobID, Text: text,
			Dangling: slot.BlobID == nil || (wantTexts && text == nil),
			Facts:    slot.Facts, Ref: refBlock(slot.Ref, homes),
		})
	}

	return BatchContainer{
		Container: shaped.container, Revision: ContainerRevision(shaped.slots, shaped.frontmatter),
		Frontmatter: shaped.frontmatter, Blocks: blocks,
	}
}
