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
	r := newRig(t, quiet())
	backend := &staticBackend{
		state: EngineReady, ports: &EnginePorts{PG: 1, Chaos: 2}, root: r.root,
		ready: func(context.Context) (*Store, error) { return r.store, nil },
	}
	srv := httptest.NewServer(NewHandler(backend))
	t.Cleanup(srv.Close)
	return r, srv
}

type answer struct {
	status int
	header http.Header
	body   map[string]any
	raw    string
}

func call(t *testing.T, srv *httptest.Server, method, path string, headers map[string]string, body string) answer {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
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
	defer resp.Body.Close()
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

func sectionsOfAnswer(a answer) []map[string]any {
	var out []map[string]any
	for _, s := range a.body["sections"].([]any) {
		out = append(out, s.(map[string]any))
	}
	return out
}

func TestHealthReportsTheEngineBackend(t *testing.T) {
	r, srv := serving(t)
	a := call(t, srv, http.MethodGet, "/health", nil, "")
	if a.status != 200 || a.body["ok"] != true || a.body["backend"] != "engine" || a.body["engine"] != "ready" || a.body["root"] != r.root {
		t.Fatalf("health = %d %s", a.status, a.raw)
	}
	ports := a.body["engine_ports"].(map[string]any)
	if ports["pg"] != 1.0 || ports["chaos"] != 2.0 {
		t.Fatalf("ports = %v", ports)
	}
}

func TestWriteBodyLandsInTheEngineAndProjectsTheWorkingTree(t *testing.T) {
	r, srv := serving(t)
	if a := ferry(t, srv, "write_body", map[string]any{"node_id": "note.md", "sections": []any{map[string]any{"text": "alpha\n\nbeta"}}}); a.status != 200 {
		t.Fatalf("write = %d %s", a.status, a.raw)
	}
	if got := r.read(t, "note.md"); got != "alpha\n\nbeta" {
		t.Fatalf("file = %q", got)
	}
	read := ferry(t, srv, "read_body", map[string]any{"node_id": "note.md"})
	sections := sectionsOfAnswer(read)
	if read.status != 200 || len(sections) != 1 || sections[0]["text"] != "alpha\n\nbeta" || sections[0]["id"] == "" {
		t.Fatalf("read = %d %s", read.status, read.raw)
	}
}

func TestAnExternalEditIngestsOnReadTheWorkingTreeIsAuthoritative(t *testing.T) {
	r, srv := serving(t)
	ferry(t, srv, "write_body", map[string]any{"node_id": "note.md", "sections": []any{map[string]any{"text": "from the app"}}})
	r.write(t, "note.md", "from obsidian")
	sections := sectionsOfAnswer(ferry(t, srv, "read_body", map[string]any{"node_id": "note.md"}))
	if len(sections) != 1 || sections[0]["text"] != "from obsidian" {
		t.Fatalf("sections = %v", sections)
	}
}

func TestApplySectionOpsGoesLiveWithDurableSlotIdentity(t *testing.T) {
	r, srv := serving(t)
	ferry(t, srv, "write_body", map[string]any{"node_id": "note.md", "sections": []any{map[string]any{"text": "alpha"}}})
	id := sectionsOfAnswer(ferry(t, srv, "read_body", map[string]any{"node_id": "note.md"}))[0]["id"]
	a := ferry(t, srv, "apply_section_ops", map[string]any{"node_id": "note.md", "ops": []any{map[string]any{"op": "update", "section_id": id, "text": "ALPHA"}}})
	if a.status != 200 || r.read(t, "note.md") != "ALPHA" {
		t.Fatalf("apply = %d %s", a.status, a.raw)
	}
}

func TestHistoryIsTheGraphRevisionsListAndReconstruct(t *testing.T) {
	_, srv := serving(t)
	for _, text := range []string{"v1", "v2"} {
		ferry(t, srv, "write_body", map[string]any{"node_id": "note.md", "sections": []any{map[string]any{"text": text}}})
	}
	a := ferry(t, srv, "read_body_revisions", map[string]any{"node_id": "note.md"})
	revisions := a.body["revisions"].([]any)
	if a.status != 200 || len(revisions) < 2 {
		t.Fatalf("revisions = %d %s", a.status, a.raw)
	}
	oldest := revisions[len(revisions)-1].(map[string]any)["revision"]
	at := ferry(t, srv, "read_body_at", map[string]any{"node_id": "note.md", "revision": oldest})
	sections := sectionsOfAnswer(at)
	if at.status != 200 || len(sections) != 1 || sections[0]["text"] != "v1" {
		t.Fatalf("at = %d %s", at.status, at.raw)
	}
	one := ferry(t, srv, "read_body_revisions", map[string]any{"node_id": "note.md", "limit": 1.9})
	if got := one.body["revisions"].([]any); len(got) != 1 {
		t.Fatalf("limit 1.9 = %s", one.raw)
	}
}

func TestRefusalsAnswerTheirStatus(t *testing.T) {
	_, srv := serving(t)
	ferry(t, srv, "write_body", map[string]any{"node_id": "note.md", "sections": []any{map[string]any{"text": "a"}}})
	for _, tc := range []struct {
		verb   string
		args   any
		status int
		error  string
	}{
		{"no_such_verb", map[string]any{}, 400, "unsupported_verb: no_such_verb"},
		{"read_body", map[string]any{"node_id": "../escape.md"}, 400, "invalid_path: ../escape.md escapes the served root."},
		{"read_body", map[string]any{"node_id": "binary.png"}, 400, "unsupported_file: binary.png is not a markdown body (.md/.markdown)."},
		{"read_body", map[string]any{}, 400, "invalid_path: empty or malformed node id."},
		{"apply_section_ops", map[string]any{"node_id": "note.md", "ops": []any{map[string]any{"op": "update", "section_id": "nonesuch", "text": "x"}}}, 409, "stale_section: section nonesuch is not part of node note.md."},
		{"apply_section_ops", map[string]any{"node_id": "note.md", "ops": []any{map[string]any{"op": "update", "text": "x"}}}, 500, "apply_section_ops: op[0] (update) is missing section_id."},
		{"apply_section_ops", map[string]any{"node_id": "note.md", "ops": "nope"}, 400, "bad_request: "},
		{"write_body", map[string]any{"node_id": "note.md", "sections": "nope"}, 400, "bad_request: "},
		{"mentions", map[string]any{"id": " "}, 400, "bad_request: mentions needs a node id."},
		{"search", map[string]any{"query": " "}, 400, "bad_request: search needs a non-empty query."},
	} {
		a := ferry(t, srv, tc.verb, tc.args)
		got, _ := a.body["error"].(string)
		if a.status != tc.status || !strings.HasPrefix(got, tc.error) {
			t.Errorf("%s %v = %d %q, want %d %q", tc.verb, tc.args, a.status, got, tc.status, tc.error)
		}
	}
}

func TestAMalformedEnvelopeIsABadRequest(t *testing.T) {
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
	_, srv := serving(t)
	ferry(t, srv, "write_body", map[string]any{"node_id": "Brain Soup/idea.md", "sections": []any{map[string]any{"text": "x"}}})
	a := ferry(t, srv, "copy_reference", map[string]any{"node_id": "Brain Soup/idea.md"})
	if a.status != 200 || a.body["compound"] != "[[idea]] (Brain Soup/idea.md)" || a.body["title"] != "idea" || a.body["id"] != "Brain Soup/idea.md" || a.body["address_form"] != "path" {
		t.Fatalf("reference = %d %s", a.status, a.raw)
	}
	fresh := ferry(t, srv, "copy_reference", map[string]any{"node_id": "fresh.markdown"})
	if fresh.body["compound"] != "[[fresh]] (fresh.markdown)" {
		t.Fatalf("fresh = %s", fresh.raw)
	}
	for _, id := range []string{"../out.md", "binary.png"} {
		if a := ferry(t, srv, "copy_reference", map[string]any{"node_id": id}); a.status != 400 {
			t.Errorf("%s = %d", id, a.status)
		}
	}
}

func TestTagsAndSearchRideTheFerry(t *testing.T) {
	_, srv := serving(t)
	ferry(t, srv, "write_body", map[string]any{"node_id": "a.md", "sections": []any{map[string]any{"text": "hello #focus world"}}})
	ferry(t, srv, "write_body", map[string]any{"node_id": "b.md", "sections": []any{map[string]any{"text": "#focus and #calm"}}})
	tags := ferry(t, srv, "list_tags", map[string]any{})
	if tags.raw != `{"tags":[{"tag":"#calm","count":1},{"tag":"#focus","count":2}]}` {
		t.Fatalf("tags = %s", tags.raw)
	}
	by := ferry(t, srv, "list_by_tag", map[string]any{"tag": "#calm"})
	if by.raw != `{"tag":"#calm","node_ids":["b.md"]}` {
		t.Fatalf("by tag = %s", by.raw)
	}
	search := ferry(t, srv, "search", map[string]any{"query": "anything", "scope": "a", "k": 3})
	if search.raw != `{"hits":[],"armsQueried":[],"armsDark":["fts","semantic"]}` {
		t.Fatalf("search = %s", search.raw)
	}
	mentions := ferry(t, srv, "mentions", map[string]any{"id": "a.md"})
	if mentions.raw != `{"linked":[],"unlinked":[]}` {
		t.Fatalf("mentions = %s", mentions.raw)
	}
}

func TestCORSEchoesTheWebviewOriginAndAllowsPrivateNetworkPreflights(t *testing.T) {
	_, srv := serving(t)
	a := call(t, srv, http.MethodOptions, "/body", map[string]string{
		"Origin": "http://tauri.localhost", "Access-Control-Request-Method": "POST",
		"Access-Control-Request-Headers": "content-type", "Access-Control-Request-Private-Network": "true",
	}, "")
	if a.status != 204 || a.header.Get("Access-Control-Allow-Origin") != "http://tauri.localhost" ||
		a.header.Get("Access-Control-Allow-Private-Network") != "true" || a.header.Get("Access-Control-Allow-Credentials") != "true" ||
		!strings.Contains(a.header.Get("Vary"), "Origin") {
		t.Fatalf("preflight = %d %v", a.status, a.header)
	}
	plain := call(t, srv, http.MethodOptions, "/body", nil, "")
	if plain.status != 204 || plain.header.Get("Access-Control-Allow-Origin") != "*" ||
		!strings.Contains(plain.header.Get("Access-Control-Allow-Headers"), "content-type") ||
		plain.header.Get("Access-Control-Allow-Credentials") != "" || plain.header.Get("Access-Control-Allow-Private-Network") != "" {
		t.Fatalf("plain preflight = %d %v", plain.status, plain.header)
	}
}

func TestNothingElseIsServedNotEvenMCP(t *testing.T) {
	_, srv := serving(t)
	for _, tc := range [][2]string{{"GET", "/mcp"}, {"POST", "/mcp"}, {"GET", "/body"}, {"POST", "/health"}, {"GET", "/"}} {
		a := call(t, srv, tc[0], tc[1], nil, "{}")
		if a.status != 404 || a.body["error"] != "not found" {
			t.Errorf("%s %s = %d %s", tc[0], tc[1], a.status, a.raw)
		}
	}
}

func TestRequestsWaitForTheEngineInsteadOfFailingDuringBoot(t *testing.T) {
	r := newRig(t, quiet())
	release := make(chan struct{})
	backend := &staticBackend{
		state: EngineBooting, root: r.root,
		ready: func(ctx context.Context) (*Store, error) {
			select {
			case <-release:
				return r.store, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}
	srv := httptest.NewServer(NewHandler(backend))
	defer srv.Close()
	health := call(t, srv, http.MethodGet, "/health", nil, "")
	if health.body["engine"] != "booting" || health.body["engine_ports"] != nil || health.body["ok"] != true {
		t.Fatalf("health = %s", health.raw)
	}
	done := make(chan answer, 1)
	go func() { done <- ferry(t, srv, "read_body", map[string]any{"node_id": "x.md"}) }()
	close(release)
	if a := <-done; a.status != 200 {
		t.Fatalf("read = %d %s", a.status, a.raw)
	}
}

func TestAFailedBootRefusesEveryBodyVerbAndReportsNotOK(t *testing.T) {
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
	a := ferry(t, srv, "read_body", map[string]any{"node_id": "a.md"})
	if a.status != 500 || a.body["error"] != "store_error: the engine failed to boot: refused" {
		t.Fatalf("read = %d %s", a.status, a.raw)
	}
}

func TestARequestThatGivesUpWhileWaitingIsDroppedQuietly(t *testing.T) {
	backend := &staticBackend{state: EngineBooting, root: "/r", ready: func(ctx context.Context) (*Store, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	ctx, cancel := context.WithCancel(bg)
	req := httptest.NewRequest(http.MethodPost, "/body", strings.NewReader(`{"verb":"read_body"}`)).WithContext(ctx)
	rec := httptest.NewRecorder()
	cancel()
	NewHandler(backend).ServeHTTP(rec, req)
	if rec.Body.Len() != 0 {
		t.Fatalf("answered a cancelled request: %s", rec.Body.String())
	}
}

func TestWriteJSONAnswersAnEncodeFailureAs500(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, nil, 200, map[string]any{"bad": make(chan int)})
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "encode failed") {
		t.Fatalf("answer = %d %s", rec.Code, rec.Body.String())
	}
}

func TestLimitOfTruncatesTowardZeroAndHoldsTo32Bits(t *testing.T) {
	for in, want := range map[float64]int{1.9: 1, -1.9: -1, 0: 0, 1e12: 2147483647, -1e12: -2147483648} {
		if got := limitOf(in); got != want {
			t.Errorf("limitOf(%v) = %d, want %d", in, got, want)
		}
	}
}

type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

func TestABodyThatCannotBeReadAnswers500(t *testing.T) {
	r := newRig(t, quiet())
	backend := &staticBackend{state: EngineReady, root: r.root, ready: func(context.Context) (*Store, error) { return r.store, nil }}
	req := httptest.NewRequest(http.MethodPost, "/body", brokenBody{})
	rec := httptest.NewRecorder()
	NewHandler(backend).ServeHTTP(rec, req)
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "connection reset") {
		t.Fatalf("answer = %d %s", rec.Code, rec.Body.String())
	}
}
