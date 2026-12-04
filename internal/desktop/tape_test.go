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
var recordedHeaders = []string{
	"allow", "idempotent-replayed", "preference-applied",
	"access-control-allow-origin", "access-control-allow-private-network", "vary",
}

func TestTheSidecarTapeMeetsItsSchema(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(tapeDir, "tape.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc, "$id")
	rewritten, _ := json.Marshal(doc)
	var schema jsonschema.Schema
	if err := json.Unmarshal(rewritten, &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	tape, err := os.ReadFile(filepath.Join(tapeDir, "sidecar.json"))
	if err != nil {
		t.Fatal(err)
	}
	var instance any
	if err := json.Unmarshal(tape, &instance); err != nil {
		t.Fatal(err)
	}
	if err := resolved.Validate(instance); err != nil {
		t.Fatalf("sidecar.json does not meet tape.schema.json: %v", err)
	}
}

func loadSidecarTape(t *testing.T) tapeFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(tapeDir, "sidecar.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tape tapeFile
	if err := json.Unmarshal(raw, &tape); err != nil {
		t.Fatal(err)
	}
	if tape.Door != "sidecar" || len(tape.Cases) != sidecarCases {
		t.Fatalf("door %q with %d cases, want %d", tape.Door, len(tape.Cases), sidecarCases)
	}
	return tape
}

// tapeBackend is the sidecar's backend for one case: the store over the
// fixture engine, in the state the case names.
func tapeBackend(state string, r *rig) *staticBackend {
	b := &staticBackend{state: EngineState(state), root: r.root}
	switch state {
	case "booting":
		b.ready = func(ctx context.Context) (*Store, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
	case "failed":
		b.ready = func(context.Context) (*Store, error) {
			return nil, refuse(CodeStoreError, "the engine failed to boot: refused")
		}
	default:
		b.state = EngineReady
		b.ports = &EnginePorts{PG: 1, Chaos: 2}
		b.ready = func(context.Context) (*Store, error) { return r.store, nil }
	}
	return b
}

func TestTheSidecarReplaysTheRecordedTape(t *testing.T) {
	for _, c := range loadSidecarTape(t).Cases {
		t.Run(c.ID, func(t *testing.T) {
			r := newRig(t, quiet())
			srv := httptest.NewServer(NewHandler(tapeBackend(c.Setup.State, r)))
			defer srv.Close()
			for i, step := range c.Steps {
				if step.Request == nil {
					t.Fatalf("step %d: the sidecar door has request steps only", i)
				}
				got := send(t, srv, *step.Request)
				for _, problem := range diffResponse(*step.Response, got) {
					t.Errorf("step %d (%s %s): %s", i, step.Request.Method, step.Request.Path, problem)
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

func send(t *testing.T, srv *httptest.Server, want tapeRequest) observed {
	t.Helper()
	target := srv.URL + want.Path
	if len(want.Query) > 0 {
		keys := make([]string, 0, len(want.Query))
		for k := range want.Query {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		values := url.Values{}
		for _, k := range keys {
			values.Set(k, want.Query[k])
		}
		target += "?" + values.Encode()
	}
	var body io.Reader
	contentType := ""
	switch {
	case want.RawBody != nil:
		body = strings.NewReader(*want.RawBody)
	case want.Body != nil:
		body = strings.NewReader(string(*want.Body))
		contentType = "application/json"
	}
	req, err := http.NewRequest(want.Method, target, body)
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range want.Headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)

	media := ""
	if header := resp.Header.Get("Content-Type"); header != "" {
		if parsed, _, err := mime.ParseMediaType(header); err == nil {
			media = strings.ToLower(parsed)
		} else {
			media = strings.ToLower(strings.TrimSpace(strings.SplitN(header, ";", 2)[0]))
		}
	}
	out := observed{status: resp.StatusCode, contentType: media, headers: map[string]string{}, body: string(raw)}
	for _, name := range recordedHeaders {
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
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return []string{fmt.Sprintf("%s: recorded an object, actual %v", path, got)}
		}
		var out []string
		for k, wv := range w {
			gv, present := g[k]
			if !present {
				out = append(out, fmt.Sprintf("%s.%s: recorded %v, absent", path, k, wv))
				continue
			}
			out = append(out, diffValue(wv, gv, path+"."+k)...)
		}
		for k, gv := range g {
			if _, recorded := w[k]; !recorded {
				out = append(out, fmt.Sprintf("%s.%s: not recorded, actual %v", path, k, gv))
			}
		}
		return out
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return []string{fmt.Sprintf("%s: recorded %v, actual %v", path, want, got)}
		}
		var out []string
		for i := range w {
			out = append(out, diffValue(w[i], g[i], fmt.Sprintf("%s[%d]", path, i))...)
		}
		return out
	case string:
		if placeholderMatches(w, got) {
			return nil
		}
	}
	if !reflect.DeepEqual(want, got) {
		return []string{fmt.Sprintf("%s: recorded %v, actual %v", path, want, got)}
	}
	return nil
}

// placeholderMatches is the typed matches the tape's sidecar file uses.
func placeholderMatches(want string, got any) bool {
	switch want {
	case "<<string>>":
		s, ok := got.(string)
		return ok && s != ""
	case "<<number>>":
		_, ok := got.(float64)
		return ok
	case "<<any>>":
		return got != nil
	}
	return false
}

func TestThePlaceholdersMatchTypedAndAnythingElseCompareLiterally(t *testing.T) {
	for _, tc := range []struct {
		want, got any
		ok        bool
	}{
		{"<<string>>", "x", true}, {"<<string>>", "", false}, {"<<string>>", 1.0, false},
		{"<<number>>", 1.5, true}, {"<<number>>", "1", false},
		{"<<any>>", map[string]any{}, true}, {"<<any>>", nil, false},
		{"<<other>>", "<<other>>", true}, {"<<other>>", "x", false},
		{[]any{"a"}, []any{"a"}, true}, {[]any{"a"}, []any{"a", "b"}, false}, {[]any{"a"}, "a", false},
		{map[string]any{"k": 1.0}, map[string]any{"k": 1.0, "extra": 2.0}, false},
		{map[string]any{"k": 1.0, "gone": 2.0}, map[string]any{"k": 1.0}, false},
		{map[string]any{"k": 1.0}, "k", false},
	} {
		if got := len(diffValue(tc.want, tc.got, "v")) == 0; got != tc.ok {
			t.Errorf("diffValue(%v, %v) matched = %v, want %v", tc.want, tc.got, got, tc.ok)
		}
	}
}
