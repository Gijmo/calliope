package chaosdial

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/stellar-core-go/mcpclient"
)

func bg() context.Context { return context.Background() }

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
	err = json.Unmarshal(raw, &wire)
	if err != nil {
		d.t.Fatalf("args of %s: %v", verb, err)
	}
	d.calls = append(d.calls, call{verb: verb, args: wire})

	return d.answer(verb, args)
}

func (d *fakeDoor) verbs() []string {
	out := make([]string, 0, len(d.calls))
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
	res, err := d.Admit(bg(), ops, scope, nil)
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
	asserts.NoErr(t, err)
	var out any
	err = json.Unmarshal(raw, &out)
	asserts.NoErr(t, err)

	return out
}

func lit(from, predicate, value string) Op { return OpAdd(from, predicate, Literal(value)) }

func wantErr(t *testing.T, err error, code, msg string) {
	t.Helper()
	var entry *Error
	if err == nil {
		t.Fatalf("want error %s %q, got none", code, msg)
	}
	if !asError(err, &entry) {
		t.Fatalf("want *Error, got %T: %v", err, err)
	}
	if entry.Code != code || entry.Msg != msg {
		t.Errorf("error = {%s %q}, want {%s %q}", entry.Code, entry.Msg, code, msg)
	}
}

func asError(err error, target **Error) bool {
	e := &Error{}
	ok := errors.As(err, &e)
	if ok {
		*target = e
	}

	return ok
}

func asJSONBytes(v any) []byte {
	raw, _ := json.Marshal(v)

	return raw
}
