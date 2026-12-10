package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/twmb/franz-go/pkg/kgo"

	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/verbs"
	"git.notusmi.com/rob/stellar-core-go/star"
	"git.notusmi.com/rob/stellar-core-go/star/startest"
)

const (
	restCases  = 72
	tapeDir    = "../../contract/tape"
	schemaFile = "tape.schema.json"
	pinned     = "2026-12-03T12:00:00.000Z"
	openAPI    = "../../openapi.json"
)

func recordedHeaders() []string {
	return []string{
		"allow",
		"idempotent-replayed",
		"preference-applied",
		"access-control-allow-origin",
		"access-control-allow-private-network",
		"vary",
	}
}

type tapeFile struct {
	Door  string     `json:"door"`
	Cases []tapeCase `json:"cases"`
}

type tapeCase struct {
	ID    string            `json:"id"`
	Env   map[string]string `json:"env"`
	Setup struct {
		Seed struct {
			Revisions []notes.RevisionRow      `json:"revisions"`
			Deltas    []notes.RevisionDeltaRow `json:"deltas"`
		} `json:"seed"`
		Faults struct {
			Telemetry *string `json:"telemetry"`
		} `json:"faults"`
	} `json:"setup"`
	Steps []tapeStep `json:"steps"`
}

type tapeStep struct {
	Request      *tapeRequest               `json:"request"`
	Response     *tapeResponse              `json:"response"`
	Emits        *[]tapeEmit                `json:"emits"`
	FocusMessage json.RawMessage            `json:"focus_message"`
	Fault        map[string]json.RawMessage `json:"fault"`
	Chaos        []chaosdial.Op             `json:"chaos"`
}

type tapeRequest struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   json.RawMessage   `json:"query"`
	Headers map[string]string `json:"headers"`
	Body    json.RawMessage   `json:"body"`
	RawBody *string           `json:"raw_body"`
}

type tapeResponse struct {
	Status      int               `json:"status"`
	ContentType string            `json:"content_type"`
	Headers     map[string]string `json:"headers"`
	Body        any               `json:"body"`
}

type tapeEmit struct {
	Topic string  `json:"topic"`
	Key   *string `json:"key"`
	Value any     `json:"value"`
}

// capture records every produced record, in order, as the tape's fakes do.
type capture struct {
	mu    sync.Mutex
	fault error
	got   []tapeEmit
}

func (c *capture) Produce(_ context.Context, records ...*kgo.Record) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fault != nil {
		return c.fault
	}
	for _, record := range records {
		value, err := parseEmitted(record.Value)
		if err != nil {
			return err
		}
		var key *string
		if record.Key != nil {
			k := string(record.Key)
			key = &k
		}
		c.got = append(c.got, tapeEmit{Topic: record.Topic, Key: key, Value: value})
	}

	return nil
}

func (c *capture) take() []tapeEmit {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.got
	c.got = nil

	return out
}

// tapeFaultError is a failure whose text the tape recorded.
type tapeFaultError string

func (f tapeFaultError) Error() string { return string(f) }

type jtiFault struct {
	notes.JtiStore

	message *string
}

func (j *jtiFault) ClaimJti(ctx context.Context, jti string, exp int64) (bool, error) {
	if *j.message != "" {
		return false, tapeFaultError(*j.message)
	}

	return j.JtiStore.ClaimJti(ctx, jti, exp)
}

// running is one case's fresh door.
type running struct {
	base     string
	emitted  *capture
	be       *backend
	focus    *bus.FocusRegister
	opID     string
	jtiFault *string
}

// startDoor serves calliope through star.Run on the case's fixture: Boot
// wires the seeded backend, the capturing producers and the pinned clock in
// place of the database and the bus; the door, the gate and the verbs are the
// star's own.
func startDoor(t *testing.T, client tapeCase) *running {
	t.Helper()
	getenv := func(name string) string { return client.Env[name] }
	backend := fixtureBackend(getenv)
	ctx := context.Background()
	for _, row := range client.Setup.Seed.Revisions {
		err := backend.revisions.ImportRevision(ctx, row)
		asserts.NoErr(t, err)
	}
	for _, row := range client.Setup.Seed.Deltas {
		err := backend.revisions.ImportDelta(ctx, row)
		asserts.NoErr(t, err)
	}
	emitted := &capture{}
	now, err := time.Parse(time.RFC3339Nano, pinned)
	asserts.NoErr(t, err)
	focus := &bus.FocusRegister{}
	var telemetry bus.Producer = emitted
	if client.Setup.Faults.Telemetry != nil {
		telemetry = &capture{fault: tapeFaultError(*client.Setup.Faults.Telemetry)}
	}
	jtiMessage := ""
	reader := &running{emitted: emitted, be: backend, focus: focus, jtiFault: &jtiMessage}
	wiring := &wired{}
	served := spec(wiring, Seams{})
	served.Version = "test"
	served.Jobs = nil
	served.Boot = func(context.Context, *star.Env) error {
		wiring.deps = verbs.Deps{
			Revisions: backend.revisions, Chaos: backend.chaos, Tags: backend.tags, Containers: backend.containers,
			Focus: focus, Telemetry: telemetry, Getenv: getenv,
			Consciousness: bus.NewConsciousnessPublisher(emitted, func() time.Time { return now }),
		}
		wiring.gate = actGate{
			jti:         &jtiFault{JtiStore: backend.revisions, message: &jtiMessage},
			trustDomain: notes.ActConfigFromEnv(getenv).TrustDomain,
		}
		wiring.booted = true

		return nil
	}
	reader.base = startest.Run(t, served, append(options(wiring), star.WithEnv(client.Env))...).URL

	return reader
}

func loadTapes(t *testing.T) []tapeFile {
	t.Helper()
	schemaRaw, err := os.ReadFile(filepath.Join(tapeDir, schemaFile))
	asserts.NoErr(t, err)
	var s jsonschema.Schema
	err = json.Unmarshal(schemaRaw, &s)
	asserts.NoErr(t, err)
	resolved, err := s.Resolve(&jsonschema.ResolveOptions{BaseURI: "https://calliope.test/tape.schema.json"})
	if err != nil {
		t.Fatalf("resolving %s: %v", schemaFile, err)
	}
	names, err := filepath.Glob(filepath.Join(tapeDir, "*.json"))
	asserts.NoErr(t, err)
	var out []tapeFile
	for _, name := range names {
		if filepath.Base(name) == schemaFile {
			continue
		}
		raw, err := os.ReadFile(name)
		asserts.NoErr(t, err)
		var instance any
		err = json.Unmarshal(raw, &instance)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		err = resolved.Validate(instance)
		if err != nil {
			t.Errorf("%s does not validate against %s: %v", filepath.Base(name), schemaFile, err)
		}
		var file tapeFile
		err = json.Unmarshal(raw, &file)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if file.Door == "sidecar" {
			continue
		}
		for i := range file.Cases {
			file.Cases[i].ID = filepath.Base(name) + ": " + file.Cases[i].ID
		}
		out = append(out, file)
	}

	return out
}

func orderedQuery(raw json.RawMessage) (url.Values, []string, error) {
	vals := url.Values{}
	if len(raw) == 0 {
		return vals, nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	_, err := dec.Token()
	if err != nil {
		return nil, nil, err
	}
	var order []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, nil, err
		}
		key, _ := tok.(string)
		var value string
		err = dec.Decode(&value)
		if err != nil {
			return nil, nil, err
		}
		vals.Set(key, value)
		order = append(order, key)
	}

	return vals, order, nil
}

func encodeQuery(raw json.RawMessage) (string, error) {
	vals, order, err := orderedQuery(raw)
	if err != nil || len(order) == 0 {
		return "", err
	}
	parts := make([]string, len(order))
	for i, k := range order {
		parts[i] = url.QueryEscape(k) + "=" + url.QueryEscape(vals.Get(k))
	}

	return "?" + strings.Join(parts, "&"), nil
}

// settle waits for the case's op to finish: the door runs a call on its own
// goroutine, so an op answered 202 is not done by the time the next request is
// sent.
func (r *running) settle(t *testing.T) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, r.base+"/v1/_ops/"+r.opID, nil)
	asserts.NoErr(t, err)
	req.Header.Set("Prefer", "wait=10")
	resp, err := http.DefaultClient.Do(req)
	asserts.NoErr(t, err)
	_ = resp.Body.Close()
}

type observed struct {
	Status      int
	ContentType string
	Headers     map[string]any
	Body        any
}

func (r *running) observe(t *testing.T, req *tapeRequest) observed {
	t.Helper()
	query, err := encodeQuery(req.Query)
	asserts.NoErr(t, err)
	target := r.base + strings.Replace(req.Path, "<<op>>", r.opID, 1) + query
	if strings.HasPrefix(req.Path, "/v1/_ops/<<op>>") && r.opID != "" {
		r.settle(t)
	}
	httpReq, err := http.NewRequestWithContext(t.Context(), req.Method, target, requestBody(req))
	asserts.NoErr(t, err)
	for k, v := range req.Headers {
		httpReq.Header.Set(k, v)
	}
	if req.RawBody == nil && len(req.Body) > 0 && !hasContentType(req.Headers) {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	return observedOf(resp)
}

func hasContentType(headers map[string]string) bool {
	for k := range headers {
		if strings.EqualFold(k, "content-type") {
			return true
		}
	}

	return false
}

func requestBody(req *tapeRequest) io.Reader {
	switch {
	case req.RawBody != nil:
		return strings.NewReader(*req.RawBody)
	case len(req.Body) > 0:
		return bytes.NewReader(req.Body)
	}

	return nil
}

func observedOf(resp *http.Response) observed {
	raw, _ := io.ReadAll(resp.Body)
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	seen := map[string]any{}
	for _, name := range recordedHeaders() {
		if v := resp.Header.Get(name); v != "" {
			seen[name] = v
		}
	}
	var parsed any = string(raw)
	if strings.Contains(mediaType, "json") {
		var doc any
		if json.Unmarshal(raw, &doc) == nil {
			parsed = doc
		}
	}

	return observed{Status: resp.StatusCode, ContentType: mediaType, Headers: seen, Body: parsed}
}

func expandBody(body any) any {
	m, ok := body.(map[string]any)
	if !ok || len(m) != 1 {
		return body
	}
	file, ok := m["$file"].(string)
	if !ok {
		return body
	}
	raw, err := os.ReadFile(filepath.Join("../..", file))
	if err != nil {
		return body
	}
	var doc any
	if json.Unmarshal(raw, &doc) != nil {
		return body
	}

	return doc
}

func responseDiff(want *tapeResponse, got observed) []string {
	if want == nil {
		return nil
	}
	body := expandBody(want.Body)
	var names any
	if m, ok := body.(map[string]any); ok {
		names = m["$metric_names"]
	}
	headers := map[string]any{}
	for k, v := range want.Headers {
		headers[k] = v
	}
	expected := map[string]any{
		testStatus:      float64(want.Status),
		testContentType: want.ContentType,
		"headers":       headers,
		testBody:        body,
	}
	var extra []string
	switch {
	case names != nil:
		expected[testBody] = got.Body
		extra = metricsDiff(names, got.Body)
	case isOpenAPIFile(want.Body):
		expected[testBody] = committedDocument()
	}
	actual := map[string]any{
		testStatus:      float64(got.Status),
		testContentType: got.ContentType,
		"headers":       got.Headers,
		testBody:        got.Body,
	}

	return append(diff(expected, actual, "response"), extra...)
}

// isOpenAPIFile reports whether a recorded body stands for the committed
// openapi.json, which the served document must equal.
func isOpenAPIFile(body any) bool {
	m, ok := body.(map[string]any)

	return ok && len(m) == 1 && m["$file"] == "openapi.json"
}

// committedDocument is the committed openapi.json, parsed; nil when it will
// not read, which no served document equals.
func committedDocument() any {
	raw, err := os.ReadFile(openAPI)
	if err != nil {
		return nil
	}
	var doc any
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}

	return doc
}

func emitsDiff(want, got []tapeEmit) []string {
	return diff(toAny(want), toAny(got), "emits")
}

func toAny(emits []tapeEmit) any {
	raw, _ := json.Marshal(emits)
	var out any
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		return []any{}
	}

	return out
}

func (r *running) fault(t *testing.T, f map[string]json.RawMessage) {
	t.Helper()
	for name, raw := range f {
		switch name {
		case "chaos_admit":
			r.chaosAdmitFault(raw)
		case "held_blobs":
			r.be.fixture.FailHeldBlobs = string(raw) == `"fail"`
		case "jti":
			var message *string
			_ = json.Unmarshal(raw, &message)
			*r.jtiFault = ""
			if message != nil {
				*r.jtiFault = *message
			}
		case "drop_blob":
			var id string
			_ = json.Unmarshal(raw, &id)
			r.be.prose.ReapIDs([]string{id})
		default:
			t.Fatalf("unknown fault knob %q", name)
		}
	}
}

func (r *running) chaosAdmitFault(raw json.RawMessage) {
	var recorded []json.RawMessage
	err := json.Unmarshal(raw, &recorded)
	if err != nil || recorded == nil {
		r.be.fixture.AcceptAll()

		return
	}
	violations := make([]any, len(recorded))
	for i, v := range recorded {
		violations[i] = v
	}
	r.be.fixture.RefuseAll(violations)
}

func TestContractTape(t *testing.T) {
	t.Parallel()
	cases := 0
	for _, file := range loadTapes(t) {
		for _, c := range file.Cases {
			cases++
			t.Run(c.ID, func(t *testing.T) {
				t.Parallel()
				replay(t, c)
			})
		}
	}
	if cases != restCases {
		t.Fatalf("the tape holds %d rest cases, want %d", cases, restCases)
	}
	t.Logf("replayed %d rest cases", cases)
}

// hold is a recorded step the Go door answers differently on the packages it is
// built from. status is the status the step is held to; zero holds it to
// nothing.
type hold struct {
	status int
	reason string
}

// unreproducible are the held steps, keyed by case and step index.
func unreproducible() map[string]hold {
	return map[string]hold{
		"door.json: door/routing-refusals#16": {
			status: http.StatusNotFound,
			reason: "a bare GET /v1 is redirected to /v1/ by the dedicated listener's own mux in stellar-core-go's rest " +
				"package, which no Options field, Wrap or PlainRoute can shadow; the recorded text 404 is the TypeScript door's.",
		},
		"revisions.json: file_revisions/reads#4": {
			reason: "the Go door advertises the query form of file_revisions and serves it: GET /v1/file_revisions?repo=other " +
				"answers 200, where the TypeScript door refused it 400 bad_args.",
		},
		"revisions.json: file_revisions/reads#9": {
			reason: "the Go door advertises the query form of file_revisions and serves it: GET " +
				"/v1/file_revisions?repo=vault&file_path=b.md answers 200, where the TypeScript door refused it 400 bad_args.",
		},
	}
}

func TestHeldStepsExist(t *testing.T) {
	t.Parallel()
	steps := map[string]*tapeStep{}
	for _, file := range loadTapes(t) {
		for _, c := range file.Cases {
			for i := range c.Steps {
				steps[fmt.Sprintf("%s#%d", c.ID, i)] = &c.Steps[i]
			}
		}
	}
	for key, h := range unreproducible() {
		step, ok := steps[key]
		if !ok || step.Request == nil {
			t.Errorf("hold %q names no recorded request step", key)
		}
		if h.reason == "" {
			t.Errorf("hold %q gives no reason", key)
		}
	}
}

func replayRequest(t *testing.T, running *running, caseID string, idx int, step tapeStep) {
	t.Helper()
	running.emitted.take()
	got := running.observe(t, step.Request)
	if h, ok := unreproducible()[fmt.Sprintf("%s#%d", caseID, idx)]; ok {
		if h.status != 0 && got.Status != h.status {
			t.Errorf("step %d answered %d, want %d", idx, got.Status, h.status)
		}

		return
	}
	issues := responseDiff(step.Response, got)
	if step.Emits == nil {
		issues = append(issues, "emits: the step carries none: unrecorded")
	} else {
		issues = append(issues, emitsDiff(*step.Emits, running.emitted.take())...)
	}
	if got.Status == http.StatusAccepted {
		running.opID = opIDOf(got.Body, running.opID)
	}
	if len(issues) > 0 {
		t.Errorf("step %d (%s %s): %s", idx, step.Request.Method, step.Request.Path, brief(issues))
	}
}

// brief is the first few differences of a step, each cut to a readable
// length: the tape's bodies are large, and one wrong field is the lead.
func brief(issues []string) string {
	const most, width = 3, 400
	out := make([]string, 0, most)
	for _, issue := range issues[:min(len(issues), most)] {
		if len(issue) > width {
			issue = issue[:width] + "…"
		}
		out = append(out, issue)
	}

	return strings.Join(out, "\n  ")
}

func opIDOf(body any, current string) string {
	if m, ok := body.(map[string]any); ok {
		if id, ok := m["id"].(string); ok {
			return id
		}
	}

	return current
}

func replay(t *testing.T, client tapeCase) {
	t.Helper()
	running := startDoor(t, client)
	for idx, step := range client.Steps {
		switch {
		case len(step.FocusMessage) > 0:
			bus.HandleTelemetryMessage(running.focus, step.FocusMessage, func() time.Time {
				now, _ := time.Parse(time.RFC3339Nano, pinned)

				return now
			})
		case step.Fault != nil:
			running.fault(t, step.Fault)
		case step.Chaos != nil:
			_, err := running.be.fixture.Admit(context.Background(), step.Chaos, running.be.chaos.Scope, nil)
			if err != nil {
				t.Fatalf("step %d: chaos admit: %v", idx, err)
			}
		case step.Request != nil:
			replayRequest(t, running, client.ID, idx, step)
		default:
			t.Fatalf("step %d is none of request, focus_message, fault or chaos", idx)
		}
	}
}

const testStatus = "status"

const testContentType = "content_type"

const testBody = "body"
