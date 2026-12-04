package verbs

import (
	"context"
	"errors"

	"github.com/twmb/franz-go/pkg/kgo"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/notes"
)

var errInjected = errors.New("injected fault")

// budget fails the failAt-th facet call a verb makes; zero fails none.
type budget struct{ calls, failAt int }

func (b *budget) hit() error {
	b.calls++
	if b.failAt != 0 && b.calls == b.failAt {
		return errInjected
	}
	return nil
}

type faultDial struct {
	chaosdial.Dial
	placed chaosdial.PlacedReader
	b      *budget
}

func (d *faultDial) Admit(ctx context.Context, ops []chaosdial.Op, scope string, expect []chaosdial.Expect) (chaosdial.AdmitResult, error) {
	if err := d.b.hit(); err != nil {
		return chaosdial.AdmitResult{}, err
	}
	return d.Dial.Admit(ctx, ops, scope, expect)
}

func (d *faultDial) FindByName(ctx context.Context, kind, label string) ([]string, error) {
	if err := d.b.hit(); err != nil {
		return nil, err
	}
	return d.Dial.FindByName(ctx, kind, label)
}

func (d *faultDial) ResolveNodes(ctx context.Context, tokens []string) (map[string]string, error) {
	if err := d.b.hit(); err != nil {
		return nil, err
	}
	return d.Dial.ResolveNodes(ctx, tokens)
}

func (d *faultDial) ResolveNodeRefs(ctx context.Context, tokens []string) (map[string]chaosdial.NodeRefRow, error) {
	if err := d.b.hit(); err != nil {
		return nil, err
	}
	return d.Dial.ResolveNodeRefs(ctx, tokens)
}

func (d *faultDial) ResolveRefsEcho(ctx context.Context, refs []string) (chaosdial.RefsEcho, error) {
	if err := d.b.hit(); err != nil {
		return chaosdial.RefsEcho{}, err
	}
	return d.Dial.ResolveRefsEcho(ctx, refs)
}

func (d *faultDial) Edges(ctx context.Context, token string) ([]chaosdial.NodeEdge, error) {
	if err := d.b.hit(); err != nil {
		return nil, err
	}
	return d.Dial.Edges(ctx, token)
}

func (d *faultDial) RegisterGraph(ctx context.Context, name string) error {
	if err := d.b.hit(); err != nil {
		return err
	}
	return d.Dial.RegisterGraph(ctx, name)
}

func (d *faultDial) QuadsFrom(ctx context.Context, subjects []string, asOfTx *int64, predicates []string, graph string) ([]chaosdial.QuadRow, error) {
	if err := d.b.hit(); err != nil {
		return nil, err
	}
	return d.Dial.QuadsFrom(ctx, subjects, asOfTx, predicates, graph)
}

func (d *faultDial) ResolveScalars(ctx context.Context, hashes []string) (map[string]string, error) {
	if err := d.b.hit(); err != nil {
		return nil, err
	}
	return d.Dial.ResolveScalars(ctx, hashes)
}

func (d *faultDial) History(ctx context.Context, subjects, follow []string, graph string) ([]chaosdial.HistoryEntry, error) {
	if err := d.b.hit(); err != nil {
		return nil, err
	}
	return d.Dial.History(ctx, subjects, follow, graph)
}

func (d *faultDial) HeldBlobs(ctx context.Context, graph string) ([]string, error) {
	if err := d.b.hit(); err != nil {
		return nil, err
	}
	return d.Dial.HeldBlobs(ctx, graph)
}

func (d *faultDial) FindByValue(ctx context.Context, scope, predicate, value string) ([]string, error) {
	if err := d.b.hit(); err != nil {
		return nil, err
	}
	return d.Dial.FindByValue(ctx, scope, predicate, value)
}

func (d *faultDial) PlacedEdges(ctx context.Context, token string) ([]chaosdial.PlacedEdge, error) {
	if err := d.b.hit(); err != nil {
		return nil, err
	}
	return d.placed.PlacedEdges(ctx, token)
}

func (d *faultDial) Referrers(ctx context.Context, token string) ([]chaosdial.PlacedEdge, error) {
	if err := d.b.hit(); err != nil {
		return nil, err
	}
	return d.placed.Referrers(ctx, token)
}

type faultProse struct {
	blobs.ProseStore
	b *budget
}

func (p *faultProse) Mint(ctx context.Context, text string) (string, error) {
	if err := p.b.hit(); err != nil {
		return "", err
	}
	return p.ProseStore.Mint(ctx, text)
}

func (p *faultProse) GetText(ctx context.Context, id string) (string, bool, error) {
	if err := p.b.hit(); err != nil {
		return "", false, err
	}
	return p.ProseStore.GetText(ctx, id)
}

func (p *faultProse) GetTexts(ctx context.Context, ids []string) (map[string]string, error) {
	if err := p.b.hit(); err != nil {
		return nil, err
	}
	return p.ProseStore.GetTexts(ctx, ids)
}

func (p *faultProse) FindByContent(ctx context.Context, text string) (string, bool, error) {
	if err := p.b.hit(); err != nil {
		return "", false, err
	}
	return p.ProseStore.FindByContent(ctx, text)
}

func (p *faultProse) Search(ctx context.Context, query string, limit int) ([]blobs.SearchHit, error) {
	if err := p.b.hit(); err != nil {
		return nil, err
	}
	return p.ProseStore.Search(ctx, query, limit)
}

type faultGC struct {
	blobs.GcStore
	b *budget
}

func (g *faultGC) MaxID(ctx context.Context) (string, bool, error) {
	if err := g.b.hit(); err != nil {
		return "", false, err
	}
	return g.GcStore.MaxID(ctx)
}

func (g *faultGC) ListIDsUpTo(ctx context.Context, upTo string) ([]string, error) {
	if err := g.b.hit(); err != nil {
		return nil, err
	}
	return g.GcStore.ListIDsUpTo(ctx, upTo)
}

func (g *faultGC) ReadMarks(ctx context.Context) ([]string, error) {
	if err := g.b.hit(); err != nil {
		return nil, err
	}
	return g.GcStore.ReadMarks(ctx)
}

func (g *faultGC) WriteMarks(ctx context.Context, ids []string) error {
	if err := g.b.hit(); err != nil {
		return err
	}
	return g.GcStore.WriteMarks(ctx, ids)
}

func (g *faultGC) Reap(ctx context.Context, ids []string) (int, error) {
	if err := g.b.hit(); err != nil {
		return 0, err
	}
	return g.GcStore.Reap(ctx, ids)
}

type faultTags struct {
	notes.TagStore
	b *budget
}

func (t *faultTags) ByNode(ctx context.Context, node string) ([]notes.TagRow, error) {
	if err := t.b.hit(); err != nil {
		return nil, err
	}
	return t.TagStore.ByNode(ctx, node)
}

func (t *faultTags) Upsert(ctx context.Context, node, tag, source string) error {
	if err := t.b.hit(); err != nil {
		return err
	}
	return t.TagStore.Upsert(ctx, node, tag, source)
}

func (t *faultTags) Remove(ctx context.Context, node, tag string) error {
	if err := t.b.hit(); err != nil {
		return err
	}
	return t.TagStore.Remove(ctx, node, tag)
}

func (t *faultTags) Distinct(ctx context.Context, exclude notes.IDSet) ([]notes.TagCount, error) {
	if err := t.b.hit(); err != nil {
		return nil, err
	}
	return t.TagStore.Distinct(ctx, exclude)
}

func (t *faultTags) Carriers(ctx context.Context, tag string) ([]string, error) {
	if err := t.b.hit(); err != nil {
		return nil, err
	}
	return t.TagStore.Carriers(ctx, tag)
}

type faultRevisions struct {
	notes.RevisionStore
	b *budget
}

func (r *faultRevisions) Revisions(ctx context.Context, q notes.RevisionQuery) ([]notes.RevisionRow, error) {
	if err := r.b.hit(); err != nil {
		return nil, err
	}
	return r.RevisionStore.Revisions(ctx, q)
}

func (r *faultRevisions) DeltasFor(ctx context.Context, id int64) ([]notes.RevisionDeltaRow, error) {
	if err := r.b.hit(); err != nil {
		return nil, err
	}
	return r.RevisionStore.DeltasFor(ctx, id)
}

type faultProducer struct {
	inner bus.Producer
	b     *budget
}

func (p *faultProducer) Produce(ctx context.Context, records ...*kgo.Record) error {
	if err := p.b.hit(); err != nil {
		return err
	}
	return p.inner.Produce(ctx, records...)
}

type faultSearch struct {
	inner bus.SearchProvider
	b     *budget
}

func (s *faultSearch) Search(ctx context.Context, query, scope string, k int) (bus.SearchResponse, error) {
	if err := s.b.hit(); err != nil {
		return bus.SearchResponse{}, err
	}
	return s.inner.Search(ctx, query, scope, k)
}
