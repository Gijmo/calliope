package verbs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/tree"
)

const (
	tapeDir  = "../../contract/tape"
	pinnedAt = "2026-12-03T12:00:00.000Z"
	maxSweep = 60
)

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
	Request *struct {
		Method  string            `json:"method"`
		Path    string            `json:"path"`
		Query   json.RawMessage   `json:"query"`
		Headers map[string]string `json:"headers"`
		Body    json.RawMessage   `json:"body"`
		RawBody *string           `json:"raw_body"`
	} `json:"request"`
	Response *struct {
		ContentType string `json:"content_type"`
		Body        any    `json:"body"`
	} `json:"response"`
	FocusMessage json.RawMessage            `json:"focus_message"`
	Fault        map[string]json.RawMessage `json:"fault"`
	Chaos        []chaosdial.Op             `json:"chaos"`
}

func loadRestCases(t *testing.T) []tapeCase {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(tapeDir, "*.json"))
	if err != nil || len(names) == 0 {
		t.Fatalf("no tape under %s: %v", tapeDir, err)
	}
	var out []tapeCase
	for _, name := range names {
		if filepath.Base(name) == "tape.schema.json" {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		var file tapeFile
		if err := json.Unmarshal(raw, &file); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if file.Door == "sidecar" {
			continue
		}
		for _, c := range file.Cases {
			c.ID = filepath.Base(name) + ": " + c.ID
			out = append(out, c)
		}
	}
	return out
}

// sink is a producer that keeps what it is sent.
type sink struct{ bus.MemoryProducer }

type rig struct {
	b       *budget
	fixture *chaosdial.Fixture
	prose   *blobs.FixtureStore
	focus   *bus.FocusRegister
	session *mcp.ClientSession
}

var parsedInputs = sync.OnceValue(func() map[string]*schema {
	out := map[string]*schema{}
	for name := range defs {
		s, err := parseSchema(mustRead(inputSchemas, "inputschema/"+name+".schema.json"))
		if err != nil {
			panic(err)
		}
		out[name] = s
	}
	return out
})

func newRig(t *testing.T, c tapeCase) *rig {
	t.Helper()
	b := &budget{}
	revs := notes.NewFixtureRevisionStore()
	ctx := context.Background()
	for _, row := range c.Setup.Seed.Revisions {
		if err := revs.ImportRevision(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range c.Setup.Seed.Deltas {
		if err := revs.ImportDelta(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	fixture := chaosdial.NewFixture()
	dial := &faultDial{Dial: chaosdial.Attributing(fixture, revs), placed: fixture, b: b}
	prose := blobs.NewFixtureStore()
	now, err := time.Parse(time.RFC3339Nano, pinnedAt)
	if err != nil {
		t.Fatal(err)
	}
	telemetry := &sink{}
	if c.Setup.Faults.Telemetry != nil {
		telemetry.Err = errors.New(*c.Setup.Faults.Telemetry)
	}
	r := &rig{b: b, fixture: fixture, prose: prose, focus: &bus.FocusRegister{}}
	deps := Deps{
		Revisions:     &faultRevisions{RevisionStore: revs, b: b},
		Chaos:         &chaosdial.Facet{Dial: dial, Scope: "notes"},
		Tags:          &faultTags{TagStore: notes.NewFixtureTagStore(), b: b},
		Focus:         r.focus,
		Containers:    &tree.Facet{Blobs: &faultProse{ProseStore: prose, b: b}, Dial: dial, GC: &faultGC{GcStore: blobs.NewFixtureGc(prose), b: b}},
		Consciousness: bus.NewConsciousnessPublisher(&faultProducer{inner: &sink{}, b: b}, func() time.Time { return now }),
		Telemetry:     &faultProducer{inner: telemetry, b: b},
		Getenv:        func(name string) string { return c.Env[name] },
	}
	server := NewServer("test", deps)
	a, z := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, a, nil); err != nil {
		t.Fatal(err)
	}
	r.session, err = mcp.NewClient(&mcp.Implementation{Name: "tape", Version: "1"}, nil).Connect(ctx, z, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.session.Close() })
	return r
}

// toolCall is the verb and arguments a recorded request makes, or false when
// the request is the door's own business (a refusal, a poll, a replay).
func toolCall(step tapeStep) (string, map[string]any, bool) {
	req := step.Request
	if req == nil || step.Response == nil || step.Response.ContentType != "application/vnd.stellar.result+json" || req.RawBody != nil {
		return "", nil, false
	}
	for k := range req.Headers {
		if strings.EqualFold(k, "idempotency-key") {
			return "", nil, false
		}
	}
	segs := strings.Split(strings.TrimPrefix(req.Path, "/v1/"), "/")
	verb := segs[0]
	s, known := parsedInputs()[verb]
	if !known {
		return "", nil, false
	}
	args := map[string]any{}
	switch {
	case len(segs) == 1:
	case len(segs) == 2 && segs[1] == "live":
		args["dry_run"] = false
	case len(segs) == 3 && segs[1] == "repo":
		args["repo"] = segs[2]
	default:
		return "", nil, false
	}
	if len(req.Body) > 0 {
		var body map[string]any
		if json.Unmarshal(req.Body, &body) != nil || body == nil {
			return "", nil, false
		}
		for k, v := range body {
			args[k] = v
		}
	}
	if len(req.Query) > 0 {
		var query map[string]string
		if json.Unmarshal(req.Query, &query) != nil {
			return "", nil, false
		}
		for k, v := range query {
			p := s.prop(k)
			if p == nil || len(p.types) == 0 {
				return "", nil, false
			}
			switch p.types[0] {
			case "integer":
				n, err := strconv.ParseInt(v, 10, 64)
				if err != nil {
					return "", nil, false
				}
				args[k] = n
			case "boolean":
				b, err := strconv.ParseBool(v)
				if err != nil {
					return "", nil, false
				}
				args[k] = b
			default:
				args[k] = v
			}
		}
	}
	return verb, args, true
}

func (r *rig) call(t *testing.T, verb string, args map[string]any) map[string]any {
	t.Helper()
	res, err := r.session.CallTool(context.Background(), &mcp.CallToolParams{Name: verb, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", verb, err)
	}
	text := ""
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	raw, _ := json.Marshal(res.StructuredContent)
	var structured any
	_ = json.Unmarshal(raw, &structured)
	return map[string]any{"text": text, "structuredContent": structured, "isError": res.IsError}
}

func (r *rig) apply(t *testing.T, step tapeStep) {
	t.Helper()
	switch {
	case len(step.FocusMessage) > 0:
		bus.HandleTelemetryMessage(r.focus, step.FocusMessage, func() time.Time {
			now, _ := time.Parse(time.RFC3339Nano, pinnedAt)
			return now
		})
	case step.Fault != nil:
		r.fault(step.Fault)
	case step.Chaos != nil:
		if _, err := r.fixture.Admit(context.Background(), step.Chaos, "notes", nil); err != nil {
			t.Fatalf("chaos step: %v", err)
		}
	}
}

func (r *rig) fault(f map[string]json.RawMessage) {
	for name, raw := range f {
		switch name {
		case "chaos_admit":
			var recorded []json.RawMessage
			if json.Unmarshal(raw, &recorded) != nil || recorded == nil {
				r.fixture.AcceptAll()
				continue
			}
			violations := make([]any, len(recorded))
			for i, v := range recorded {
				violations[i] = v
			}
			r.fixture.RefuseAll(violations)
		case "held_blobs":
			r.fixture.FailHeldBlobs = string(raw) == `"fail"`
		case "drop_blob":
			var id string
			_ = json.Unmarshal(raw, &id)
			r.prose.ReapIDs([]string{id})
		}
	}
}

func TestToolsAnswerTheTape(t *testing.T) {
	for _, c := range loadRestCases(t) {
		t.Run(c.ID, func(t *testing.T) {
			r := newRig(t, c)
			for i, step := range c.Steps {
				verb, args, ok := toolCall(step)
				if !ok {
					r.apply(t, step)
					continue
				}
				got := r.call(t, verb, args)
				if issues := diff(step.Response.Body, got, "result"); len(issues) > 0 {
					t.Errorf("step %d (%s): %s", i, verb, strings.Join(issues, "\n  "))
				}
			}
		})
	}
}

// TestEveryFacetCallMayFail runs each recorded tool call with its n-th facet
// call failing, for every n it makes: a failed call is a refusal, never a
// panic, and every path a fault can take is walked.
func TestEveryFacetCallMayFail(t *testing.T) {
	for _, c := range loadRestCases(t) {
		t.Run(c.ID, func(t *testing.T) {
			for k, step := range c.Steps {
				verb, args, ok := toolCall(step)
				if !ok {
					continue
				}
				for n := 1; n <= maxSweep; n++ {
					r := newRig(t, c)
					for _, prior := range c.Steps[:k] {
						if pv, pa, ok := toolCall(prior); ok {
							r.call(t, pv, pa)
						} else {
							r.apply(t, prior)
						}
					}
					r.b.calls, r.b.failAt = 0, n
					r.call(t, verb, args)
					if r.b.calls < n {
						break
					}
				}
			}
		})
	}
}
