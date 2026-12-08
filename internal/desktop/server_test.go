package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"
)

// staticBackend is a Backend over one store.
type staticBackend struct {
	state EngineState
	ports *EnginePorts
	root  string
	ready func(context.Context) (*Store, error)
}

func (b *staticBackend) State() EngineState { return b.state }

func (b *staticBackend) Ports() *EnginePorts { return b.ports }

func (b *staticBackend) Root() string { return b.root }

func (b *staticBackend) Ready(ctx context.Context) (*Store, error) { return b.ready(ctx) }

func serving(t *testing.T) (*rig, *httptest.Server) {
	t.Helper()
	reader := newRig(t, quiet())
	backend := &staticBackend{
		state: EngineReady, ports: &EnginePorts{PG: 1, Chaos: 2}, root: reader.root,
		ready: func(context.Context) (*Store, error) { return reader.store, nil },
	}
	srv := httptest.NewServer(NewHandler(backend))
	t.Cleanup(srv.Close)

	return reader, srv
}

type answer struct {
	status int
	header http.Header
	body   map[string]any
	raw    string
}

func call(t *testing.T, srv *httptest.Server, method, path string, headers map[string]string, body string) answer {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	out := answer{status: resp.StatusCode, header: resp.Header, raw: string(raw)}
	_ = json.Unmarshal(raw, &out.body)

	return out
}

func ferry(t *testing.T, srv *httptest.Server, verb string, args any) answer {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"verb": verb, "args": args})

	return call(t, srv, http.MethodPost, "/body", map[string]string{"content-type": "application/json"}, string(body))
}

func sectionsOfAnswer(t *testing.T, a answer) []map[string]any {
	t.Helper()
	sections := asserts.As[[]any](t, a.body[sections2])
	out := make([]map[string]any, 0, len(sections))
	for _, s := range sections {
		out = append(out, asserts.As[map[string]any](t, s))
	}

	return out
}

func TestHealthReportsTheEngineBackend(t *testing.T) {
	t.Parallel()
	r, srv := serving(t)
	a := call(t, srv, http.MethodGet, "/health", nil, "")
	if a.status != 200 || a.body["ok"] != true || a.body["backend"] != "engine" || a.body["engine"] != "ready" ||
		a.body["root"] != r.root {
		t.Fatalf("health = %d %s", a.status, a.raw)
	}
	ports := asserts.As[map[string]any](t, a.body["engine_ports"])
	if ports["pg"] != 1.0 || ports["chaos"] != 2.0 {
		t.Fatalf("ports = %v", ports)
	}
}

func TestWriteBodyLandsInTheEngineAndProjectsTheWorkingTree(t *testing.T) {
	t.Parallel()
	rig, srv := serving(t)
	if answer := ferry(
		t,
		srv,
		"write_body",
		map[string]any{nodeID: testNoteMd, sections2: []any{map[string]any{text2: "alpha\n\nbeta"}}},
	); answer.status != 200 {
		t.Fatalf("write = %d %s", answer.status, answer.raw)
	}
	if got := rig.read(t, testNoteMd); got != "alpha\n\nbeta" {
		t.Fatalf("file = %q", got)
	}
	read := ferry(t, srv, readBody, map[string]any{nodeID: testNoteMd})
	sections := sectionsOfAnswer(t, read)
	if read.status != 200 || len(sections) != 1 || sections[0][text2] != "alpha\n\nbeta" || sections[0]["id"] == "" {
		t.Fatalf("read = %d %s", read.status, read.raw)
	}
}

func TestAnExternalEditIngestsOnReadTheWorkingTreeIsAuthoritative(t *testing.T) {
	t.Parallel()
	rig, srv := serving(t)
	ferry(
		t,
		srv,
		"write_body",
		map[string]any{nodeID: testNoteMd, sections2: []any{map[string]any{text2: "from the app"}}},
	)
	rig.write(t, testNoteMd, "from obsidian")
	sections := sectionsOfAnswer(t, ferry(t, srv, readBody, map[string]any{nodeID: testNoteMd}))
	if len(sections) != 1 || sections[0][text2] != "from obsidian" {
		t.Fatalf("sections = %v", sections)
	}
}

func TestApplySectionOpsGoesLiveWithDurableSlotIdentity(t *testing.T) {
	t.Parallel()
	rig, srv := serving(t)
	ferry(t, srv, "write_body", map[string]any{nodeID: testNoteMd, sections2: []any{map[string]any{text2: "alpha"}}})
	id := sectionsOfAnswer(t, ferry(t, srv, readBody, map[string]any{nodeID: testNoteMd}))[0]["id"]
	answer := ferry(
		t,
		srv,
		applySectionOps,
		map[string]any{nodeID: testNoteMd, ops2: []any{map[string]any{"op": testUpdate, "section_id": id, text2: "ALPHA"}}},
	)
	if answer.status != 200 || rig.read(t, testNoteMd) != "ALPHA" {
		t.Fatalf("apply = %d %s", answer.status, answer.raw)
	}
}

func TestHistoryIsTheGraphRevisionsListAndReconstruct(t *testing.T) {
	t.Parallel()
	_, srv := serving(t)
	for _, text := range []string{"v1", "v2"} {
		ferry(t, srv, "write_body", map[string]any{nodeID: testNoteMd, sections2: []any{map[string]any{text2: text}}})
	}
	a := ferry(t, srv, "read_body_revisions", map[string]any{nodeID: testNoteMd})
	revisions := asserts.As[[]any](t, a.body["revisions"])
	if a.status != 200 || len(revisions) < 2 {
		t.Fatalf("revisions = %d %s", a.status, a.raw)
	}
	oldest := asserts.As[map[string]any](t, revisions[len(revisions)-1])["revision"]
	at := ferry(t, srv, "read_body_at", map[string]any{nodeID: testNoteMd, "revision": oldest})
	sections := sectionsOfAnswer(t, at)
	if at.status != 200 || len(sections) != 1 || sections[0][text2] != "v1" {
		t.Fatalf("at = %d %s", at.status, at.raw)
	}
	one := ferry(t, srv, "read_body_revisions", map[string]any{nodeID: testNoteMd, "limit": 1.9})
	if got := asserts.As[[]any](t, one.body["revisions"]); len(got) != 1 {
		t.Fatalf("limit 1.9 = %s", one.raw)
	}
}

func TestRefusalsAnswerTheirStatus(t *testing.T) {
	t.Parallel()
	_, srv := serving(t)
	ferry(t, srv, "write_body", map[string]any{nodeID: testNoteMd, sections2: []any{map[string]any{text2: "a"}}})
	for _, testCase := range []struct {
		verb   string
		args   any
		status int
		error  string
	}{
		{"no_such_verb", map[string]any{}, 400, "unsupported_verb: no_such_verb"},
		{readBody, map[string]any{nodeID: "../escape.md"}, 400, "invalid_path: ../escape.md escapes the served root."},
		{
			readBody,
			map[string]any{nodeID: testBinaryPng},
			400,
			"unsupported_file: binary.png is not a markdown body (.md/.markdown).",
		},
		{readBody, map[string]any{}, 400, "invalid_path: empty or malformed node id."},
		{
			applySectionOps,
			map[string]any{
				nodeID: testNoteMd,
				ops2:   []any{map[string]any{"op": testUpdate, "section_id": testNonesuch, text2: "x"}},
			},
			409,
			"stale_section: section nonesuch is not part of node note.md.",
		},
		{
			applySectionOps,
			map[string]any{nodeID: testNoteMd, ops2: []any{map[string]any{"op": testUpdate, text2: "x"}}},
			500,
			"apply_section_ops: op[0] (update) is missing section_id.",
		},
		{applySectionOps, map[string]any{nodeID: testNoteMd, ops2: "nope"}, 400, "bad_request: "},
		{"write_body", map[string]any{nodeID: testNoteMd, sections2: "nope"}, 400, "bad_request: "},
		{"mentions", map[string]any{"id": " "}, 400, "bad_request: mentions needs a node id."},
		{"search", map[string]any{"query": " "}, 400, "bad_request: search needs a non-empty query."},
	} {
		a := ferry(t, srv, testCase.verb, testCase.args)
		got, _ := a.body["error"].(string)
		if a.status != testCase.status || !strings.HasPrefix(got, testCase.error) {
			t.Errorf("%s %v = %d %q, want %d %q", testCase.verb, testCase.args, a.status, got, testCase.status, testCase.error)
		}
	}
}

func TestAMalformedEnvelopeIsABadRequest(t *testing.T) {
	t.Parallel()
	_, srv := serving(t)
	for _, body := range []string{"", "[]", "{}", `{"verb":5}`, "null", `{"verb":"read_body","args":7}`} {
		a := call(t, srv, http.MethodPost, "/body", nil, body)
		if a.status != 400 {
			t.Errorf("body %q = %d %s", body, a.status, a.raw)
		}
	}
	if a := call(t, srv, http.MethodPost, "/body", nil, "{not json"); a.status != 500 || a.body["error"] == nil {
		t.Errorf("unparseable body = %d %s", a.status, a.raw)
	}
}

func TestCopyReferenceAnswersTheCompoundWithThePathAsTheIDHalf(t *testing.T) {
	t.Parallel()
	_, srv := serving(t)
	ferry(t, srv, "write_body", map[string]any{nodeID: testBrainSoupIdeaMd, sections2: []any{map[string]any{text2: "x"}}})
	a := ferry(t, srv, "copy_reference", map[string]any{nodeID: testBrainSoupIdeaMd})
	if a.status != 200 || a.body["compound"] != "[[idea]] (Brain Soup/idea.md)" || a.body["title"] != "idea" ||
		a.body["id"] != testBrainSoupIdeaMd ||
		a.body["address_form"] != "path" {
		t.Fatalf("reference = %d %s", a.status, a.raw)
	}
	fresh := ferry(t, srv, "copy_reference", map[string]any{nodeID: "fresh.markdown"})
	if fresh.body["compound"] != "[[fresh]] (fresh.markdown)" {
		t.Fatalf("fresh = %s", fresh.raw)
	}
	for _, id := range []string{"../out.md", testBinaryPng} {
		if a := ferry(t, srv, "copy_reference", map[string]any{nodeID: id}); a.status != 400 {
			t.Errorf("%s = %d", id, a.status)
		}
	}
}

func TestTagsAndSearchRideTheFerry(t *testing.T) {
	t.Parallel()
	_, srv := serving(t)
	ferry(
		t,
		srv,
		"write_body",
		map[string]any{nodeID: testAMd, sections2: []any{map[string]any{text2: "hello #focus world"}}},
	)
	ferry(
		t,
		srv,
		"write_body",
		map[string]any{nodeID: "b.md", sections2: []any{map[string]any{text2: "#focus and #calm"}}},
	)
	tags := ferry(t, srv, "list_tags", map[string]any{})
	if tags.raw != `{"tags":[{"tag":"#calm","count":1},{"tag":"#focus","count":2}]}` {
		t.Fatalf("tags = %s", tags.raw)
	}
	by := ferry(t, srv, "list_by_tag", map[string]any{"tag": testCalm})
	if by.raw != `{"tag":"#calm","node_ids":["b.md"]}` {
		t.Fatalf("by tag = %s", by.raw)
	}
	search := ferry(t, srv, "search", map[string]any{"query": "anything", "scope": "a", "k": 3})
	if search.raw != `{"hits":[],"armsQueried":[],"armsDark":["fts","semantic"]}` {
		t.Fatalf("search = %s", search.raw)
	}
	mentions := ferry(t, srv, "mentions", map[string]any{"id": testAMd})
	if mentions.raw != `{"linked":[],"unlinked":[]}` {
		t.Fatalf("mentions = %s", mentions.raw)
	}
}

func TestCORSEchoesTheWebviewOriginAndAllowsPrivateNetworkPreflights(t *testing.T) {
	t.Parallel()
	_, srv := serving(t)
	answer := call(t, srv, http.MethodOptions, "/body", map[string]string{
		"Origin": "http://tauri.localhost", "Access-Control-Request-Method": testPost,
		"Access-Control-Request-Headers": "content-type", "Access-Control-Request-Private-Network": true2,
	}, "")
	if answer.status != 204 || answer.header.Get("Access-Control-Allow-Origin") != "http://tauri.localhost" ||
		answer.header.Get("Access-Control-Allow-Private-Network") != true2 ||
		answer.header.Get("Access-Control-Allow-Credentials") != true2 ||
		!strings.Contains(answer.header.Get("Vary"), "Origin") {
		t.Fatalf("preflight = %d %v", answer.status, answer.header)
	}
	plain := call(t, srv, http.MethodOptions, "/body", nil, "")
	if plain.status != 204 || plain.header.Get("Access-Control-Allow-Origin") != "*" ||
		!strings.Contains(plain.header.Get("Access-Control-Allow-Headers"), "content-type") ||
		plain.header.Get("Access-Control-Allow-Credentials") != "" ||
		plain.header.Get("Access-Control-Allow-Private-Network") != "" {
		t.Fatalf("plain preflight = %d %v", plain.status, plain.header)
	}
}

func TestNothingElseIsServedNotEvenMCP(t *testing.T) {
	t.Parallel()
	_, srv := serving(t)
	for _, testCase := range [][2]string{
		{testGet, "/mcp"},
		{testPost, "/mcp"},
		{testGet, "/body"},
		{testPost, "/health"},
		{testGet, "/"},
	} {
		a := call(t, srv, testCase[0], testCase[1], nil, "{}")
		if a.status != 404 || a.body["error"] != "not found" {
			t.Errorf("%s %s = %d %s", testCase[0], testCase[1], a.status, a.raw)
		}
	}
}

func TestRequestsWaitForTheEngineInsteadOfFailingDuringBoot(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	release := make(chan struct{})
	backend := &staticBackend{
		state: EngineBooting, root: rig.root,
		ready: func(ctx context.Context) (*Store, error) {
			select {
			case <-release:
				return rig.store, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}
	srv := httptest.NewServer(NewHandler(backend))
	defer srv.Close()
	health := call(t, srv, http.MethodGet, "/health", nil, "")
	if health.body["engine"] != testBooting || health.body["engine_ports"] != nil || health.body["ok"] != true {
		t.Fatalf("health = %s", health.raw)
	}
	done := make(chan answer, 1)
	go func() { done <- ferry(t, srv, readBody, map[string]any{nodeID: "x.md"}) }()
	close(release)
	if a := <-done; a.status != 200 {
		t.Fatalf("read = %d %s", a.status, a.raw)
	}
}

func TestAFailedBootRefusesEveryBodyVerbAndReportsNotOK(t *testing.T) {
	t.Parallel()
	backend := &staticBackend{
		state: EngineFailed, root: "/r",
		ready: func(context.Context) (*Store, error) {
			return nil, refuse(CodeStoreError, "the engine failed to boot: refused")
		},
	}
	srv := httptest.NewServer(NewHandler(backend))
	defer srv.Close()
	if a := call(t, srv, http.MethodGet, "/health", nil, ""); a.body["ok"] != false || a.body["engine"] != "failed" {
		t.Fatalf("health = %s", a.raw)
	}
	a := ferry(t, srv, readBody, map[string]any{nodeID: testAMd})
	if a.status != 500 || a.body["error"] != "store_error: the engine failed to boot: refused" {
		t.Fatalf("read = %d %s", a.status, a.raw)
	}
}

func TestARequestThatGivesUpWhileWaitingIsDroppedQuietly(t *testing.T) {
	t.Parallel()
	backend := &staticBackend{state: EngineBooting, root: "/r", ready: func(ctx context.Context) (*Store, error) {
		<-ctx.Done()

		return nil, ctx.Err()
	}}
	ctx, cancel := context.WithCancel(bg)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/body", strings.NewReader(`{"verb":"read_body"}`))
	rec := httptest.NewRecorder()
	cancel()
	NewHandler(backend).ServeHTTP(rec, req)
	if rec.Body.Len() != 0 {
		t.Fatalf("answered a cancelled request: %s", rec.Body.String())
	}
}

func TestWriteJSONAnswersAnEncodeFailureAs500(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	writeJSON(rec, nil, 200, map[string]any{"bad": make(chan int)})
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "encode failed") {
		t.Fatalf("answer = %d %s", rec.Code, rec.Body.String())
	}
}

func TestLimitOfTruncatesTowardZeroAndHoldsTo32Bits(t *testing.T) {
	t.Parallel()
	for in, want := range map[float64]int{1.9: 1, -1.9: -1, 0: 0, 1e12: 2147483647, -1e12: -2147483648} {
		if got := limitOf(in); got != want {
			t.Errorf("limitOf(%v) = %d, want %d", in, got, want)
		}
	}
}

type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { return 0, errConnectionReset }

func TestABodyThatCannotBeReadAnswers500(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	backend := &staticBackend{
		state: EngineReady,
		root:  r.root,
		ready: func(context.Context) (*Store, error) { return r.store, nil },
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/body", brokenBody{})
	rec := httptest.NewRecorder()
	NewHandler(backend).ServeHTTP(rec, req)
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "connection reset") {
		t.Fatalf("answer = %d %s", rec.Code, rec.Body.String())
	}
}

const testBinaryPng = "binary.png"

const testBrainSoupIdeaMd = "Brain Soup/idea.md"

const testCalm = "#calm"

const testPost = "POST"

const testGet = "GET"

const testBooting = "booting"

var errConnectionReset = errors.New("connection reset")
