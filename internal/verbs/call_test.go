package verbs

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"
	"git.notusmi.com/rob/stellar-core-go/star/verb"
)

// outcome is one call's answer as a test reads it: a refusal as "code:
// detail", or the result as the door marshals it.
type outcome struct {
	IsError    bool
	Text       string
	Structured map[string]any
}

// invoke runs the verb All(d) serves under name over args, as the door runs it.
func invoke(t *testing.T, d Deps, name string, args json.RawMessage) outcome {
	t.Helper()
	for _, served := range All(d) {
		if served.Name == name {
			out, err := served.Invoke(context.Background(), verb.Call{Verb: name, Args: args})

			return outcomeOf(t, out, err)
		}
	}
	t.Fatalf("%s is not served", name)

	return outcome{}
}

func outcomeOf(t *testing.T, out any, err error) outcome {
	t.Helper()
	if err != nil {
		refused, ok := errors.AsType[*verb.RefusedError](err)
		if !ok {
			t.Fatalf("a failure that is not a refusal: %v", err)
		}

		return outcome{IsError: true, Text: refused.Code + ": " + refused.Detail}
	}
	raw, err := json.Marshal(out)
	asserts.NoErr(t, err)
	var structured map[string]any
	err = json.Unmarshal(raw, &structured)
	asserts.NoErr(t, err)

	return outcome{Text: string(raw), Structured: structured}
}

// callOn runs one verb over args marshalled as its JSON body.
func callOn(t *testing.T, d Deps, name string, args map[string]any) outcome {
	t.Helper()
	raw, err := json.Marshal(args)
	asserts.NoErr(t, err)

	return invoke(t, d, name, raw)
}

// textOf is a reply as a test reads it: a refusal as "code: detail", else
// the result's JSON.
func textOf(t *testing.T, r *reply) string {
	t.Helper()
	if r.refused != nil {
		return r.refused.Code + ": " + r.refused.Detail
	}
	raw, err := json.Marshal(r.value)
	asserts.NoErr(t, err)

	return string(raw)
}
