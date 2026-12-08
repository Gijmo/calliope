package desktop

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"

	"git.notusmi.com/rob/aiws-lib/resilience/debounce"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/ordkey"
	"git.notusmi.com/rob/calliope/internal/pgdb"
	"git.notusmi.com/rob/calliope/internal/tree"
)

// notesTenant is the tenant every local container lives in.
const notesTenant = "notes"

// defaultDebounce is how long a changed file settles before it is ingested.
const defaultDebounce = 300 * time.Millisecond

// Options configure a Store.
type Options struct {
	// Pool is the engine's Postgres, the search index's home. Nil leaves search
	// dark; reads, writes and tags need no pool.
	Pool pgdb.DB
	// NoWatch leaves the working tree unwatched.
	NoWatch bool
	// Debounce is how long a changed file settles before it is ingested; zero is
	// 300ms.
	Debounce time.Duration
	// Files is the store's reach to the file system.
	Files Files
}

// Files is the store's reach to the file system; a nil member is the os one.
type Files struct {
	MkdirAll   func(string, os.FileMode) error
	WriteFile  func(string, []byte, os.FileMode) error
	Rename     func(string, string) error
	NewWatcher func() (*fsnotify.Watcher, error)
}

func (f Files) mkdirAll() func(string, os.FileMode) error {
	if f.MkdirAll != nil {
		return f.MkdirAll
	}

	return os.MkdirAll
}

func (f Files) writeFile() func(string, []byte, os.FileMode) error {
	if f.WriteFile != nil {
		return f.WriteFile
	}

	return os.WriteFile
}

func (f Files) rename() func(string, string) error {
	if f.Rename != nil {
		return f.Rename
	}

	return os.Rename
}

func (f Files) newWatcher() func() (*fsnotify.Watcher, error) {
	if f.NewWatcher != nil {
		return f.NewWatcher
	}

	return fsnotify.NewWatcher
}

// Store is the desktop BodyClient over the local engine. A node's identity is
// its root-relative markdown path; its container is the graph node labelled by
// that path, minted on first write; its blocks are the sections. The working
// tree is authoritative: every read reconciles a drifted file into the engine,
// and every write projects the engine's body back onto the file.
type Store struct {
	root     string
	facet    *tree.Facet
	pool     pgdb.DB
	debounce time.Duration
	files    Files
	closed   atomic.Bool

	mu         sync.Mutex
	containers map[string]string
	projected  map[string]string
	locks      map[string]*sync.Mutex
	settlers   map[string]*debounce.Debouncer[struct{}, struct{}]
	watcher    *fsnotify.Watcher

	searchMu    sync.Mutex
	searchReady bool
}

var _ BodyClient = (*Store)(nil)

// New is a Store serving root over facet, watching root unless opts say not.
// A watcher that cannot start leaves the store unwatched.
func New(root string, facet *tree.Facet, opts Options) *Store {
	abs, _ := filepath.Abs(root)
	store := &Store{
		root: abs, facet: facet, pool: opts.Pool, debounce: opts.Debounce, files: opts.Files,
		containers: map[string]string{}, projected: map[string]string{},
		locks:    map[string]*sync.Mutex{},
		settlers: map[string]*debounce.Debouncer[struct{}, struct{}]{},
	}
	if store.debounce <= 0 {
		store.debounce = defaultDebounce
	}
	if !opts.NoWatch {
		store.watcher = startWatch(abs, opts.Files.newWatcher(), store.noteChanged)
	}

	return store
}

// Root is the served directory, absolute.
func (s *Store) Root() string { return s.root }

// Facet is the engine facet: the container verbs ride the same one.
func (s *Store) Facet() *tree.Facet { return s.facet }

// Close stops the watcher and drops every pending ingest.
func (s *Store) Close() {
	s.closed.Store(true)
	s.mu.Lock()
	watcher := s.watcher
	s.watcher = nil
	settlers := s.settlers
	s.settlers = map[string]*debounce.Debouncer[struct{}, struct{}]{}
	s.mu.Unlock()
	if watcher != nil {
		_ = watcher.Close()
	}
	for _, d := range settlers {
		d.Cancel()
	}
}

// Scan is the boot catch-up: it ingests every served file that drifted from the
// engine (on a first run, everything: the working tree seeds the store). A file
// that fails to ingest does not sink the scan; the next read retries it.
func (s *Store) Scan(ctx context.Context) {
	for _, abs := range walkTree(s.root) {
		if ctx.Err() != nil {
			return
		}
		nodeID := nodeIDOf(s.root, abs)
		unlock := s.lock(abs)
		_, _ = s.ingest(ctx, nodeID, abs)
		unlock()
	}
}

// ReadBody is the node's body as sections, sorted by order key; a node with no
// body reads as empty.
func (s *Store) ReadBody(ctx context.Context, nodeID string) ([]tree.Section, error) {
	abs, err := resolve(s.root, nodeID)
	if err != nil {
		return nil, err
	}
	defer s.lock(abs)()
	blocks, err := s.ingest(ctx, nodeID, abs)
	if err != nil {
		return nil, err
	}

	return tree.SectionsOf(blocks), nil
}

// SaveBody coarse-saves: the engine's body becomes sections, and the file is
// projected from them.
func (s *Store) SaveBody(ctx context.Context, nodeID string, sections []tree.SectionInput) error {
	abs, err := resolve(s.root, nodeID)
	if err != nil {
		return err
	}
	defer s.lock(abs)()
	blocks, err := s.ingest(ctx, nodeID, abs)
	if err != nil {
		return err
	}
	if ops := tree.BodyDiffOps(blocks, sections); len(ops) > 0 {
		_, err := s.write(ctx, s.cached(nodeID), ops)
		if err != nil {
			return err
		}
	}
	texts := make([]string, len(sections))
	for i, sec := range sections {
		texts[i] = sec.Text
	}

	return s.project(ctx, nodeID, abs, strings.Join(texts, sectionSep))
}

// EditSection replaces one section's prose, leaving every other section and
// the order untouched. A section the node does not hold is stale_section.
func (s *Store) EditSection(ctx context.Context, nodeID, sectionID, text string) (tree.Section, error) {
	abs, err := resolve(s.root, nodeID)
	if err != nil {
		return tree.Section{}, err
	}
	defer s.lock(abs)()
	blocks, err := s.ingest(ctx, nodeID, abs)
	if err != nil {
		return tree.Section{}, err
	}
	var hit *tree.Block
	for i := range blocks {
		if blocks[i].Slot == sectionID {
			hit = &blocks[i]
		}
	}
	if hit == nil {
		return tree.Section{}, staleSection(sectionID, nodeID)
	}
	if sectionOf(*hit).Text != text {
		op := tree.Op{Kind: tree.KindUpdate, Slot: hit.Slot, OldBlobID: blobOf(*hit), Text: text}
		_, err = s.write(ctx, s.cached(nodeID), []tree.Op{op})
		if err != nil {
			return tree.Section{}, err
		}
	}
	fresh, err := s.blocks(ctx, nodeID)
	if err != nil {
		return tree.Section{}, err
	}
	err = s.project(ctx, nodeID, abs, projectionOf(fresh))
	if err != nil {
		return tree.Section{}, err
	}

	return tree.Section{ID: hit.Slot, Text: text, OrderKey: hit.Position}, nil
}

// ReadRevisions is the body's write-events, newest first: the engine's own
// transactions on the container. limit counts from the newest; a negative limit
// drops that many of the oldest.
func (s *Store) ReadRevisions(ctx context.Context, nodeID string, limit int) ([]RevisionMeta, error) {
	abs, err := resolve(s.root, nodeID)
	if err != nil {
		return nil, err
	}
	unlock := s.lock(abs)
	_, err = s.ingest(ctx, nodeID, abs)
	unlock()
	if err != nil {
		return nil, err
	}
	entries, err := tree.ContainerHistory(ctx, s.facet, s.cached(nodeID))
	if err != nil {
		return nil, fmt.Errorf("tree.ContainerHistory: %w", err)
	}
	end := limit
	if end < 0 {
		end = max(len(entries)+limit, 0)
	}
	end = min(end, len(entries))
	out := make([]RevisionMeta, 0, end)
	for i := len(entries) - 1; i >= len(entries)-end; i-- {
		historyEntry := entries[i]
		author := historyEntry.Author
		if author == "" {
			author = "human"
		}
		out = append(out, RevisionMeta{
			Revision: strconv.FormatInt(historyEntry.Tx, 10), Kind: "save", AuthoredBy: author, Sections: 1,
		})
	}

	return out, nil
}

// ReadRevisionAt is the body as it stood at the transaction a revision names.
// A revision that is no number reads as empty, as does one predating the body.
func (s *Store) ReadRevisionAt(ctx context.Context, nodeID, revision string) ([]tree.Section, error) {
	_, err := resolve(s.root, nodeID)
	if err != nil {
		return nil, err
	}
	txn, ok := parseInt(revision)
	if !ok {
		return []tree.Section{}, nil
	}
	container, err := s.container(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	read, err := tree.ReadContainer(ctx, s.facet, container, tree.ReadOpts{AsOfTx: &txn})
	if err != nil {
		return nil, fmt.Errorf("tree.ReadContainer: %w", err)
	}

	return tree.SectionsOf(read.Blocks), nil
}

func projectionOf(blocks []tree.Block) string {
	texts := make([]string, len(blocks))
	for i, b := range blocks {
		if b.Text != nil {
			texts[i] = *b.Text
		}
	}

	return strings.Join(texts, sectionSep)
}

func sha(text string) string {
	sum := sha256.Sum256([]byte(text))

	return hex.EncodeToString(sum[:])
}

// HasBody is the block count of each node id; one that fails to read counts 0.
func (s *Store) HasBody(ctx context.Context, nodeIDs []string) (map[string]int, error) {
	out := make(map[string]int, len(nodeIDs))
	for _, nodeID := range nodeIDs {
		out[nodeID] = 0
		abs, err := resolve(s.root, nodeID)
		if err != nil {
			continue
		}
		unlock := s.lock(abs)
		blocks, err := s.ingest(ctx, nodeID, abs)
		unlock()
		if err == nil {
			out[nodeID] = len(blocks)
		}
	}

	return out, nil
}

// lock serialises the work on one path and returns its release.
func (s *Store) lock(abs string) func() {
	s.mu.Lock()
	mutex := s.locks[abs]
	if mutex == nil {
		mutex = &sync.Mutex{}
		s.locks[abs] = mutex
	}
	s.mu.Unlock()
	mutex.Lock()

	return mutex.Unlock
}

// lineFeeds spells every line ending as a line feed.
func lineFeeds(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

func removals(blocks []tree.Block) []tree.Op {
	var ops []tree.Op
	for _, b := range blocks {
		if b.BlobID != nil {
			ops = append(ops, tree.Op{Kind: tree.KindRemove, Slot: b.Slot, Position: b.Position, BlobID: *b.BlobID})
		}
	}

	return ops
}

func (s *Store) container(ctx context.Context, nodeID string) (string, error) {
	s.mu.Lock()
	cached, ok := s.containers[nodeID]
	s.mu.Unlock()
	if ok {
		return cached, nil
	}
	existing, err := s.facet.Dial.FindByName(ctx, "node", nodeID)
	if err != nil {
		return "", fmt.Errorf("chaosdial.Dial.FindByName: %w", err)
	}
	if len(existing) > 1 {
		return "", refuse(CodeAmbiguousIdentity,
			fmt.Sprintf("%s resolves to %d containers — reconcile them first.", nodeID, len(existing)))
	}
	var token string
	if len(existing) == 1 {
		token = existing[0]
	} else {
		res, err := s.facet.Dial.Admit(ctx, []chaosdial.Op{chaosdial.OpCreate("node", nodeID)}, notesTenant, nil)
		if err != nil {
			return "", fmt.Errorf("%w", err)
		}
		if len(res.Minted) == 0 {
			return "", refuse(CodeStoreError, "could not mint a container: "+nodeID)
		}
		token = res.Minted[0]
	}
	s.mu.Lock()
	s.containers[nodeID] = token
	s.mu.Unlock()

	return token, nil
}

// cached is the container of a node whose body was just read: reading it put
// the container in the cache.
func (s *Store) cached(nodeID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.containers[nodeID]
}

func blobOf(b tree.Block) string {
	if b.BlobID == nil {
		return ""
	}

	return *b.BlobID
}

func (s *Store) blocks(ctx context.Context, nodeID string) ([]tree.Block, error) {
	container, err := s.container(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	read, err := tree.ReadContainer(ctx, s.facet, container, tree.ReadOpts{})
	if err != nil {
		return nil, fmt.Errorf("tree.ReadContainer: %w", err)
	}

	return read.Blocks, nil
}

func (s *Store) write(ctx context.Context, container string, ops []tree.Op) (tree.WriteResult, error) {
	res, err := tree.WriteContainer(ctx, s.facet, container, ops, notesTenant)
	if err != nil {
		return res, fmt.Errorf("%w", err)
	}

	return res, nil
}

func staleSection(sectionID, nodeID string) error {
	return refuse(CodeStaleSection, fmt.Sprintf("section %s is not part of node %s.", sectionID, nodeID))
}

func sectionOf(block tree.Block) tree.Section {
	text := ""
	if block.Text != nil {
		text = *block.Text
	}

	return tree.Section{ID: block.Slot, Text: text, OrderKey: block.Position}
}

func (s *Store) remember(nodeID, text string) {
	s.mu.Lock()
	s.projected[nodeID] = sha(text)
	s.mu.Unlock()
}

// project writes text over the file atomically and records it as projected.
func (s *Store) project(ctx context.Context, nodeID, abs, text string) error {
	dir := filepath.Dir(abs)
	err := s.files.mkdirAll()(dir, dirMode)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, ".calliope-tmp-"+strconv.Itoa(os.Getpid())+"-"+rand.Text())
	err = s.files.writeFile()(tmp, []byte(text), fileMode)
	if err != nil {
		return err
	}
	err = s.files.rename()(tmp, abs)
	if err != nil {
		_ = os.Remove(tmp)

		return err
	}
	s.remember(nodeID, text)
	s.index(ctx, nodeID, text)

	return nil
}

// ingest reconciles one file into the engine when it drifted: git add, run
// lazily. It answers the container's blocks after the ingest. A file the
// engine disagrees with becomes one block, because block boundaries are what
// the user states, not what a file implies.
func (s *Store) ingest(ctx context.Context, nodeID, abs string) ([]tree.Block, error) {
	fileText, missing, err := readFileText(abs)
	if err != nil {
		return nil, err
	}
	blocks, err := s.blocks(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	projected := projectionOf(blocks)

	if missing {
		return s.ingestGone(ctx, nodeID, blocks)
	}
	if fileText == projected && len(blocks) > 0 {
		s.index(ctx, nodeID, fileText)

		return blocks, nil
	}
	if fileText == projected || (fileText == "" && len(blocks) == 0) {
		return blocks, nil
	}

	return s.ingestDrift(ctx, nodeID, blocks, fileText)
}

func readFileText(abs string) (string, bool, error) {
	raw, err := os.ReadFile(filepath.Clean(abs))
	missing := isNotExist(err)
	if err != nil && !missing {
		return "", false, fmt.Errorf("os.ReadFile: %w", err)
	}

	return lineFeeds(strings.ToValidUTF8(string(raw), "�")), missing, nil
}

func (s *Store) ingestDrift(
	ctx context.Context,
	nodeID string,
	blocks []tree.Block,
	fileText string,
) ([]tree.Block, error) {
	ops := ingestOps(blocks, fileText)
	if len(ops) > 0 {
		_, err := s.write(ctx, s.cached(nodeID), ops)
		if err != nil {
			return nil, err
		}
	}
	s.remember(nodeID, fileText)
	s.index(ctx, nodeID, fileText)

	return s.blocks(ctx, nodeID)
}

func ingestOps(blocks []tree.Block, fileText string) []tree.Op {
	switch {
	case len(blocks) == 0:
		return []tree.Op{{Kind: tree.KindAdd, Text: fileText, Position: ordkey.Sequence(1)[0]}}
	case fileText == "":
		return removals(blocks)
	}

	return append(
		[]tree.Op{{Kind: tree.KindUpdate, Slot: blocks[0].Slot, OldBlobID: blobOf(blocks[0]), Text: fileText}},
		removals(blocks[1:])...,
	)
}

// parseInt reads the integer a string opens with, as a lenient parse does: blanks
// first, an optional sign, then digits; the rest is ignored.
func parseInt(text string) (int64, bool) {
	tester := strings.TrimSpace(text)
	end := 0
	if strings.HasPrefix(tester, "+") || strings.HasPrefix(tester, "-") {
		end = 1
	}
	for end < len(tester) && tester[end] >= '0' && tester[end] <= '9' {
		end++
	}
	n, err := strconv.ParseInt(tester[:end], 10, 64)

	return n, err == nil
}

// ingestGone follows a deleted working-tree file: an empty container agrees; a
// non-empty one is emptied, since deletion is a working-tree edit, recoverable
// from history like any git deletion.
func (s *Store) ingestGone(ctx context.Context, nodeID string, blocks []tree.Block) ([]tree.Block, error) {
	ops := removals(blocks)
	if len(ops) == 0 {
		return blocks, nil
	}
	_, err := s.write(ctx, s.cached(nodeID), ops)
	if err != nil {
		return nil, err
	}
	s.unindex(ctx, nodeID)

	return []tree.Block{}, nil
}

const fileMode os.FileMode = 0o666
