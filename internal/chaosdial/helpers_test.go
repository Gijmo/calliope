package chaosdial

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"git.notusmi.com/rob/stellar-core-go/mcpclient"
)

var bg = context.Background()

const scope = "notes"

func hex64(c string) string { return strings.Repeat(c, 64) }

// call is one verb a fakeDoor was asked for.
type call struct {
	verb string
	args map[string]any
}

// fakeDoor is a Caller answering from a function; it records every call as the
// JSON the wire would carry.
type fakeDoor struct {
	t      *testing.T
	answer func(verb string, args map[string]any) (mcpclient.Reply, error)
	calls  []call
}

func (d *fakeDoor) CallReply(_ context.Context, verb string, args map[string]any) (mcpclient.Reply, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		d.t.Fatalf("args of %s are not JSON: %v", verb, err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		d.t.Fatalf("args of %s: %v", verb, err)
	}
	d.calls = append(d.calls, call{verb: verb, args: wire})
	return d.answer(verb, args)
}

func (d *fakeDoor) verbs() []string {
	out := []string{}
	for _, c := range d.calls {
		out = append(out, c.verb)
	}
	return out
}

// structured answers with a structured body.
func structured(v any) func(string, map[string]any) (mcpclient.Reply, error) {
	return func(string, map[string]any) (mcpclient.Reply, error) {
		raw, _ := json.Marshal(v)
		return mcpclient.Reply{Structured: raw}, nil
	}
}

func replyOf(v any) mcpclient.Reply {
	raw, _ := json.Marshal(v)
	return mcpclient.Reply{Structured: raw}
}

func refusedWith(code, detail string) func(string, map[string]any) (mcpclient.Reply, error) {
	return func(verb string, _ map[string]any) (mcpclient.Reply, error) {
		text, _ := json.Marshal(map[string]string{"code": code, "detail": detail})
		return mcpclient.Reply{}, &mcpclient.ToolError{Verb: verb, Text: string(text), Code: code, Detail: detail}
	}
}

func liveOn(t *testing.T, chaos, themis *fakeDoor, direct bool) *Live {
	t.Helper()
	opts := Options{DirectCapture: &direct, Lookup: noEnv}
	if chaos != nil {
		opts.Chaos = chaos
	}
	if themis != nil {
		opts.Themis = themis
	}
	return NewLive(opts)
}

func noEnv(string) (string, bool) { return "", false }

func mustAdmit(t *testing.T, d Dial, ops []Op) AdmitResult {
	t.Helper()
	res, err := d.Admit(bg, ops, scope, nil)
	if err != nil {
		t.Fatalf("Admit: %v", err)
	}
	return res
}

func same(t *testing.T, name string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		gj, _ := json.Marshal(got)
		wj, _ := json.Marshal(want)
		t.Errorf("%s = %s, want %s", name, gj, wj)
	}
}

func asJSON(t *testing.T, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func lit(from, predicate, value string) Op { return OpAdd(from, predicate, Literal(value)) }

func wantErr(t *testing.T, err error, code, msg string) {
	t.Helper()
	var e *Error
	if err == nil {
		t.Fatalf("want error %s %q, got none", code, msg)
	}
	if !asError(err, &e) {
		t.Fatalf("want *Error, got %T: %v", err, err)
	}
	if e.Code != code || e.Msg != msg {
		t.Errorf("error = {%s %q}, want {%s %q}", e.Code, e.Msg, code, msg)
	}
}

func asError(err error, target **Error) bool {
	e, ok := err.(*Error)
	if ok {
		*target = e
	}
	return ok
}

func ptr[T any](v T) *T { return &v }

func asJSONBytes(v any) []byte {
	raw, _ := json.Marshal(v)
	return raw
}
