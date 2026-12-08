package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"github.com/google/jsonschema-go/jsonschema"
)

const (
	tapeDir      = "../../contract/tape"
	sidecarCases = 9
)

type tapeFile struct {
	Door  string     `json:"door"`
	Cases []tapeCase `json:"cases"`
}

type tapeCase struct {
	ID    string            `json:"id"`
	Setup tapeSetup         `json:"setup"`
	Steps []tapeStep        `json:"steps"`
	Env   map[string]string `json:"env"`
}

type tapeSetup struct {
	State string `json:"state"`
}

type tapeStep struct {
	Request  *tapeRequest  `json:"request"`
	Response *tapeResponse `json:"response"`
}

type tapeRequest struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   map[string]string `json:"query"`
	Headers map[string]string `json:"headers"`
	Body    *json.RawMessage  `json:"body"`
	RawBody *string           `json:"raw_body"`
}

type tapeResponse struct {
	Status      int               `json:"status"`
	ContentType string            `json:"content_type"`
	Headers     map[string]string `json:"headers"`
	Body        any               `json:"body"`
}

// recordedHeaders is the allow-list of response headers a tape records.
func recordedHeaders() []string {
	return []string{
		"allow", "idempotent-replayed", "preference-applied",
		"access-control-allow-origin", "access-control-allow-private-network", "vary",
	}
}

func TestTheSidecarTapeMeetsItsSchema(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join(tapeDir, "tape.schema.json"))
	asserts.NoErr(t, err)
	var doc map[string]any
	err = json.Unmarshal(raw, &doc)
	asserts.NoErr(t, err)
	delete(doc, "$id")
	rewritten, _ := json.Marshal(doc)
	var schema jsonschema.Schema
	err = json.Unmarshal(rewritten, &schema)
	asserts.NoErr(t, err)
	resolved, err := schema.Resolve(nil)
	asserts.NoErr(t, err)
	tape, err := os.ReadFile(filepath.Join(tapeDir, "sidecar.json"))
	asserts.NoErr(t, err)
	var instance any
	err = json.Unmarshal(tape, &instance)
	asserts.NoErr(t, err)
	err = resolved.Validate(instance)
	if err != nil {
		t.Fatalf("sidecar.json does not meet tape.schema.json: %v", err)
	}
}

func loadSidecarTape(t *testing.T) tapeFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(tapeDir, "sidecar.json"))
	asserts.NoErr(t, err)
	var tape tapeFile
	err = json.Unmarshal(raw, &tape)
	asserts.NoErr(t, err)
	if tape.Door != "sidecar" || len(tape.Cases) != sidecarCases {
		t.Fatalf("door %q with %d cases, want %d", tape.Door, len(tape.Cases), sidecarCases)
	}

	return tape
}

// tapeBackend is the sidecar's backend for one case: the store over the
// fixture engine, in the state the case names.
func tapeBackend(state string, reader *rig) *staticBackend {
	buf := &staticBackend{state: EngineState(state), root: reader.root}
	switch state {
	case testBooting:
		buf.ready = func(ctx context.Context) (*Store, error) {
			<-ctx.Done()

			return nil, ctx.Err()
		}
	case "failed":
		buf.ready = func(context.Context) (*Store, error) {
			return nil, refuse(CodeStoreError, "the engine failed to boot: refused")
		}
	default:
		buf.state = EngineReady
		buf.ports = &EnginePorts{PG: 1, Chaos: 2}
		buf.ready = func(context.Context) (*Store, error) { return reader.store, nil }
	}

	return buf
}

func TestTheSidecarReplaysTheRecordedTape(t *testing.T) {
	t.Parallel()
	for _, tapeCase := range loadSidecarTape(t).Cases {
		t.Run(tapeCase.ID, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, quiet())
			srv := httptest.NewServer(NewHandler(tapeBackend(tapeCase.Setup.State, r)))
			defer srv.Close()
			for idx, step := range tapeCase.Steps {
				if step.Request == nil {
					t.Fatalf("step %d: the sidecar door has request steps only", idx)
				}
				got := send(t, srv, *step.Request)
				for _, problem := range diffResponse(*step.Response, got) {
					t.Errorf("step %d (%s %s): %s", idx, step.Request.Method, step.Request.Path, problem)
				}
			}
		})
	}
}

type observed struct {
	status      int
	contentType string
	headers     map[string]string
	body        any
}

func tapeTarget(base string, want tapeRequest) string {
	target := base + want.Path
	if len(want.Query) == 0 {
		return target
	}
	keys := make([]string, 0, len(want.Query))
	for k := range want.Query {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	values := url.Values{}
	for _, k := range keys {
		values.Set(k, want.Query[k])
	}

	return target + "?" + values.Encode()
}

func tapeBody(want tapeRequest) (io.Reader, string) {
	switch {
	case want.RawBody != nil:
		return strings.NewReader(*want.RawBody), ""
	case want.Body != nil:
		return strings.NewReader(string(*want.Body)), "application/json"
	}

	return nil, ""
}

func mediaOf(header string) string {
	if header == "" {
		return ""
	}
	parsed, _, err := mime.ParseMediaType(header)
	if err == nil {
		return strings.ToLower(parsed)
	}

	return strings.ToLower(strings.TrimSpace(strings.SplitN(header, ";", 2)[0]))
}

func send(t *testing.T, srv *httptest.Server, want tapeRequest) observed {
	t.Helper()
	body, contentType := tapeBody(want)
	req, err := http.NewRequestWithContext(t.Context(), want.Method, tapeTarget(srv.URL, want), body)
	asserts.NoErr(t, err)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range want.Headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	asserts.NoErr(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)

	media := mediaOf(resp.Header.Get("Content-Type"))
	out := observed{status: resp.StatusCode, contentType: media, headers: map[string]string{}, body: string(raw)}
	for _, name := range recordedHeaders() {
		if v := resp.Header.Get(name); v != "" {
			out.headers[name] = v
		}
	}
	if strings.Contains(media, "json") {
		var parsed any
		if json.Unmarshal(raw, &parsed) == nil {
			out.body = parsed
		}
	}

	return out
}

func diffResponse(want tapeResponse, got observed) []string {
	var out []string
	if want.Status != got.status {
		out = append(out, fmt.Sprintf("status: recorded %d, actual %d", want.Status, got.status))
	}
	if want.ContentType != got.contentType {
		out = append(out, fmt.Sprintf("content_type: recorded %q, actual %q", want.ContentType, got.contentType))
	}
	wantHeaders := want.Headers
	if wantHeaders == nil {
		wantHeaders = map[string]string{}
	}
	if !reflect.DeepEqual(wantHeaders, got.headers) {
		out = append(out, fmt.Sprintf("headers: recorded %v, actual %v", wantHeaders, got.headers))
	}

	return append(out, diffValue(want.Body, got.body, "body")...)
}

// diffValue is deep equality, in both directions, where a string equal to a
// placeholder is a typed match. Object key order is not significant.
func diffValue(want, got any, path string) []string {
	switch writer := want.(type) {
	case map[string]any:
		return diffObject(writer, got, path)
	case []any:
		return diffArray(writer, got, path)
	case string:
		if placeholderMatches(writer, got) {
			return nil
		}
	}
	if !reflect.DeepEqual(want, got) {
		return []string{fmt.Sprintf("%s: recorded %v, actual %v", path, want, got)}
	}

	return nil
}

func diffObject(writer map[string]any, got any, path string) []string {
	graph, ok := got.(map[string]any)
	if !ok {
		return []string{fmt.Sprintf("%s: recorded an object, actual %v", path, got)}
	}
	var out []string
	for key, wantValue := range writer {
		gotValue, present := graph[key]
		if !present {
			out = append(out, fmt.Sprintf("%s.%s: recorded %v, absent", path, key, wantValue))

			continue
		}
		out = append(out, diffValue(wantValue, gotValue, path+"."+key)...)
	}
	for k, gotValue := range graph {
		if _, recorded := writer[k]; !recorded {
			out = append(out, fmt.Sprintf("%s.%s: not recorded, actual %v", path, k, gotValue))
		}
	}

	return out
}

func diffArray(writer []any, got any, path string) []string {
	graph, ok := got.([]any)
	if !ok || len(graph) != len(writer) {
		return []string{fmt.Sprintf("%s: recorded %v, actual %v", path, writer, got)}
	}
	var out []string
	for i := range writer {
		out = append(out, diffValue(writer[i], graph[i], fmt.Sprintf("%s[%d]", path, i))...)
	}

	return out
}

// placeholderMatches is the typed matches the tape's sidecar file uses.
func placeholderMatches(want string, got any) bool {
	switch want {
	case testString:
		s, ok := got.(string)

		return ok && s != ""
	case testNumber:
		_, ok := got.(float64)

		return ok
	case testAny:
		return got != nil
	}

	return false
}

func TestThePlaceholdersMatchTypedAndAnythingElseCompareLiterally(t *testing.T) {
	t.Parallel()
	for _, testCase := range []struct {
		want, got any
		ok        bool
	}{
		{testString, "x", true}, {testString, "", false}, {testString, 1.0, false},
		{testNumber, 1.5, true}, {testNumber, "1", false},
		{testAny, map[string]any{}, true}, {testAny, nil, false},
		{testOther, testOther, true}, {testOther, "x", false},
		{[]any{"a"}, []any{"a"}, true}, {[]any{"a"}, []any{"a", "b"}, false}, {[]any{"a"}, "a", false},
		{map[string]any{"k": 1.0}, map[string]any{"k": 1.0, "extra": 2.0}, false},
		{map[string]any{"k": 1.0, "gone": 2.0}, map[string]any{"k": 1.0}, false},
		{map[string]any{"k": 1.0}, "k", false},
	} {
		if got := len(diffValue(testCase.want, testCase.got, "v")) == 0; got != testCase.ok {
			t.Errorf("diffValue(%v, %v) matched = %v, want %v", testCase.want, testCase.got, got, testCase.ok)
		}
	}
}

const testString = "<<string>>"

const testNumber = "<<number>>"

const testAny = "<<any>>"

const testOther = "<<other>>"
