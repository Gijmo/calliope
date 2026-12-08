package desktop

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/tree"
)

func bg() context.Context { return context.Background() }

// rig is a store over the fixture engine in a fresh root.
type rig struct {
	root  string
	dial  *countingDial
	blobs *blobs.FixtureStore
	store *Store
}

// countingDial is a Fixture that counts the graph reads made through it.
type countingDial struct {
	*chaosdial.Fixture

	mu    sync.Mutex
	reads int
}

func (c *countingDial) Edges(ctx context.Context, token string) ([]chaosdial.NodeEdge, error) {
	c.bump()

	return c.Fixture.Edges(ctx, token)
}

func (c *countingDial) QuadsFrom(
	ctx context.Context,
	subjects []string,
	asOf *int64,
	preds []string,
	graph string,
) ([]chaosdial.QuadRow, error) {
	c.bump()

	return c.Fixture.QuadsFrom(ctx, subjects, asOf, preds, graph)
}

func (c *countingDial) bump() {
	c.mu.Lock()
	c.reads++
	c.mu.Unlock()
}

func (c *countingDial) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.reads
}

func newRig(t *testing.T, opts Options) *rig {
	t.Helper()
	root := t.TempDir()
	reader := &rig{
		root:  root,
		dial:  &countingDial{Fixture: chaosdial.NewFixture()},
		blobs: blobs.NewFixtureStore(),
	}
	reader.store = New(root, &tree.Facet{Blobs: reader.blobs, Dial: reader.dial}, opts)
	t.Cleanup(reader.store.Close)

	return reader
}

func (r *rig) path(nodeID string) string { return filepath.Join(r.root, filepath.FromSlash(nodeID)) }

func (r *rig) write(t *testing.T, nodeID, text string) {
	t.Helper()
	abs := r.path(nodeID)
	err := os.MkdirAll(filepath.Dir(abs), 0o755)
	asserts.NoErr(t, err)
	err = os.WriteFile(abs, []byte(text), 0o644)
	asserts.NoErr(t, err)
}

func (r *rig) read(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(r.path(testNoteMd))
	asserts.NoErr(t, err)

	return string(raw)
}

func (r *rig) save(t *testing.T, nodeID string, texts ...string) {
	t.Helper()
	in := make([]tree.SectionInput, len(texts))
	for i, text := range texts {
		in[i] = tree.SectionInput{Text: text}
	}
	err := r.store.SaveBody(bg(), nodeID, in)
	asserts.NoErr(t, err)
}

func (r *rig) body(t *testing.T, nodeID string) []tree.Section {
	t.Helper()
	got, err := r.store.ReadBody(bg(), nodeID)
	asserts.NoErr(t, err)

	return got
}

func textsOf(sections []tree.Section) []string {
	out := make([]string, len(sections))
	for i, s := range sections {
		out[i] = s.Text
	}

	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}

func wantTexts(t *testing.T, got []tree.Section, want ...string) {
	t.Helper()
	if !equalStrings(textsOf(got), want) {
		t.Fatalf("texts = %q, want %q", textsOf(got), want)
	}
}

func wantRefusal(t *testing.T, err error, code, contains string) {
	t.Helper()
	var ref *RefusalError
	if !errors.As(err, &ref) {
		t.Fatalf("err = %v, want a refusal %s", err, code)
	}
	if ref.Code != code || !strings.Contains(ref.Error(), contains) {
		t.Fatalf("refusal = %q, want %s containing %q", ref.Error(), code, contains)
	}
}

func removeFile(r *rig, nodeID string) error { return os.Remove(r.path(nodeID)) }

// newLoopback serves h on a loopback port for the test's life and answers its
// URL.
func newLoopback(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	return srv.URL
}
