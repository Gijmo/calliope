//go:build engine && !windows

package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/pgdb"
	"git.notusmi.com/rob/calliope/internal/tree"
)

// These tests need a real Postgres and chaosstore, so they build only under
// the engine tag: CALLIOPE_TEST_PG_ADMIN_URL names a Postgres superuser's DSN,
// CALLIOPE_CHAOSSTORE_BIN a chaosstore binary, and the sidecar boot test takes
// CALLIOPE_BABYCHAOS_DIR instead.

const (
	envPGAdmin     = "CALLIOPE_TEST_PG_ADMIN_URL"
	envChaosBinary = "CALLIOPE_CHAOSSTORE_BIN"
)

func withDatabase(t *testing.T, admin, name string) string {
	t.Helper()
	conn, closeConn, err := Boot{}.connect(bg, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer closeConn()
	if _, err := conn.Exec(bg, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

func needEngine(t *testing.T) (admin, chaosBin string) {
	t.Helper()
	admin, chaosBin = os.Getenv(envPGAdmin), os.Getenv(envChaosBinary)
	if admin == "" {
		t.Fatal(envPGAdmin + " is not set")
	}
	return admin, chaosBin
}

func suffix() string { return strconv.FormatInt(time.Now().UnixNano(), 36) }

// engineFacet is a facet over a real Postgres blob store and a real chaosstore.
func engineFacet(t *testing.T) (*tree.Facet, *LocalDial, pgdb.DB) {
	t.Helper()
	admin, chaosBin := needEngine(t)
	if chaosBin == "" {
		t.Fatal(envChaosBinary + " is not set")
	}
	calliopeURL := withDatabase(t, admin, "calliope_t"+suffix())
	chaosURL := withDatabase(t, admin, "chaos_t"+suffix())
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	store := exec.Command(chaosBin)
	store.Env = append(os.Environ(),
		"CHAOS_BIGINT_DATABASE_URL="+chaosURL,
		"STELLAR_REST_PLAINTEXT_PORT="+strconv.Itoa(port),
		"KAFKA_BOOTSTRAP=", "CHAOS_GO_KAFKA_BOOTSTRAP=", "OTEL_SDK_DISABLED=true")
	store.Stderr = os.Stderr
	if err := store.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Process.Kill(); _ = store.Wait() })
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	if err := (Boot{Attempts: 120, Interval: 500 * time.Millisecond}).await(bg, "chaosstore", probeChaos(base)); err != nil {
		t.Fatal(err)
	}
	pool, err := pgdb.Open(bg, calliopeURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	prose := blobs.NewStore(pool)
	if err := prose.EnsureSchema(bg); err != nil {
		t.Fatal(err)
	}
	dial := NewLocalDial(base)
	if err := dial.RegisterGraph(bg, "notes"); err != nil {
		t.Fatal(err)
	}
	return &tree.Facet{Blobs: prose, Dial: dial}, dial, pool
}

func TestTheLocalEngineWritesReadsAndServesAsOfHistoryEndToEnd(t *testing.T) {
	facet, dial, _ := engineFacet(t)
	res, err := dial.Admit(bg, []chaosdial.Op{chaosdial.OpCreate("Note", "local doc")}, "notes", nil)
	if err != nil || len(res.Minted) != 1 {
		t.Fatalf("admit = %+v, %v", res, err)
	}
	doc := res.Minted[0]
	if _, err := tree.WriteContainer(bg, facet, doc, []tree.Op{
		{Kind: tree.KindAdd, Text: "the desktop's first block", Position: "a0"},
		{Kind: tree.KindAdd, Text: "and its second", Position: "a1"},
	}, "notes"); err != nil {
		t.Fatal(err)
	}
	head, err := tree.ReadContainer(bg, facet, doc, tree.ReadOpts{})
	if err != nil {
		t.Fatal(err)
	}
	wantTexts(t, tree.SectionsOf(head.Blocks), "the desktop's first block", "and its second")

	history, err := tree.ContainerHistory(bg, facet, doc)
	if err != nil || len(history) == 0 {
		t.Fatalf("history = %+v, %v", history, err)
	}
	v1 := history[len(history)-1].Tx
	slot := head.Blocks[0]
	if _, err := tree.WriteContainer(bg, facet, doc, []tree.Op{{Kind: tree.KindUpdate, Slot: slot.Slot, OldBlobID: *slot.BlobID, Text: "v2"}}, "notes"); err != nil {
		t.Fatal(err)
	}
	then, err := tree.ReadContainer(bg, facet, doc, tree.ReadOpts{AsOfTx: &v1})
	if err != nil {
		t.Fatal(err)
	}
	if got := textsOf(tree.SectionsOf(then.Blocks)); len(got) != 2 || got[0] != "the desktop's first block" {
		t.Fatalf("as of %d = %q", v1, got)
	}
}

func TestTheLocalEngineDedupesProseAcrossContainers(t *testing.T) {
	facet, dial, _ := engineFacet(t)
	write := func(label string) tree.WriteResult {
		res, err := dial.Admit(bg, []chaosdial.Op{chaosdial.OpCreate("Note", label)}, "notes", nil)
		if err != nil {
			t.Fatal(err)
		}
		out, err := tree.WriteContainer(bg, facet, res.Minted[0], []tree.Op{{Kind: tree.KindAdd, Text: "shared paragraph", Position: "a0"}}, "notes")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if a, b := write("dedupe a"), write("dedupe b"); a.BlobIDs[0] != b.BlobIDs[0] {
		t.Fatalf("blob ids %q and %q differ", a.BlobIDs[0], b.BlobIDs[0])
	}
}

func TestLocalSearchRanksPostgresFullTextHitsAndResolvesMentions(t *testing.T) {
	_, _, pool := engineFacet(t)
	r := newRig(t, Options{Pool: pool, NoWatch: true})
	r.save(t, "Ideas/blobs.md", "The blob store dedupes prose by content hash.")
	r.save(t, "Ideas/trees.md", "A tree of slots orders blocks; see [[blobs]] for the store.")
	r.save(t, "Journal/monday.md", "Nothing about storage here, only breakfast.")

	res, err := r.store.Search(bg, "blob store", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ArmsQueried) != 1 || string(res.ArmsQueried[0]) != "fts" || len(res.ArmsDark) != 1 || string(res.ArmsDark[0]) != "semantic" {
		t.Fatalf("arms = %v dark %v", res.ArmsQueried, res.ArmsDark)
	}
	if len(res.Hits) < 2 || res.Hits[0].ID != "Ideas/blobs.md" || !strings.Contains(res.Hits[0].Snippet, "blob") {
		t.Fatalf("hits = %+v", res.Hits)
	}
	for _, h := range res.Hits {
		if h.ID == "Journal/monday.md" {
			t.Fatal("an unrelated note ranked")
		}
	}
	scoped, err := r.store.Search(bg, "storage OR store", "Journal/", 0)
	if err != nil || len(scoped.Hits) != 1 || scoped.Hits[0].ID != "Journal/monday.md" {
		t.Fatalf("scoped = %+v, %v", scoped, err)
	}
	mentions, err := r.store.Mentions(bg, "Ideas/blobs.md")
	if err != nil || len(mentions.Linked) != 1 || mentions.Linked[0].ID != "Ideas/trees.md" {
		t.Fatalf("mentions = %+v, %v", mentions, err)
	}
	r.write(t, "Journal/monday.md", "surprise: a rogue blob appears")
	r.body(t, "Journal/monday.md")
	if rogue, _ := r.store.Search(bg, "rogue blob", "", 0); len(rogue.Hits) == 0 {
		t.Fatal("an external edit did not re-index")
	}
	if err := os.Remove(r.path("Journal/monday.md")); err != nil {
		t.Fatal(err)
	}
	r.body(t, "Journal/monday.md")
	if gone, _ := r.store.Search(bg, "rogue blob", "", 0); len(gone.Hits) != 0 {
		t.Fatal("a deleted note stayed in the index")
	}
}

func TestTheSidecarBootsTheBundledEngineAndServesBodies(t *testing.T) {
	payloadDir := os.Getenv(EnvPayloadDir)
	if payloadDir == "" || !exists(filepath.Join(payloadDir, "pg", "bin")) {
		t.Fatal(EnvPayloadDir + " is not set to a bundled payload")
	}
	root := t.TempDir()
	stdout, stderr := &syncBuffer{}, &syncBuffer{}
	ctx, cancel := context.WithCancel(bg)
	exited := make(chan int, 1)
	go func() {
		exited <- Run(ctx, Config{Args: []string{"--root", root}, Stdout: stdout, Stderr: stderr})
	}()
	var port int
	eventually(t, "the handshake", func() bool {
		_, err := fmt.Sscanf(stdout.String(), `{"event":"listening","port":%d}`, &port)
		return err == nil
	})
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	deadline := time.Now().Add(180 * time.Second)
	for {
		resp, err := http.Get(base + "/health")
		if err == nil {
			var health map[string]any
			_ = jsonDecode(resp, &health)
			if health["engine"] == "ready" {
				break
			}
			if health["engine"] == "failed" {
				t.Fatalf("the engine failed to boot: %s", stderr.String())
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the engine never became ready: %s", stderr.String())
		}
		time.Sleep(500 * time.Millisecond)
	}
	resp, err := http.Post(base+"/mcp", "application/json", strings.NewReader("{}"))
	if err != nil || resp.StatusCode != 404 {
		t.Fatalf("/mcp = %v, %v", resp, err)
	}
	resp, err = http.Post(base+"/body", "application/json", strings.NewReader(`{"verb":"write_body","args":{"node_id":"note.md","sections":[{"text":"fs still here"}]}}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("write_body = %v, %v", resp, err)
	}
	if !exists(filepath.Join(root, ".grace", "babychaos", "pgdata", "PG_VERSION")) {
		t.Fatal("the cluster was not initialised under the root")
	}
	cancel()
	if code := <-exited; code != 0 {
		t.Fatalf("exit = %d: %s", code, stderr.String())
	}
}

func jsonDecode(resp *http.Response, into any) error {
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(into)
}
