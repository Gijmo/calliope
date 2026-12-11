package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/stellar-core-go/admitcapture"
	"git.notusmi.com/rob/stellar-core-go/chaosid"
	"git.notusmi.com/rob/stellar-core-go/mcpclient"
	"git.notusmi.com/rob/stellar-core-go/result"
)

const (
	localTimeout = 30 * time.Second
	// LocalAuthor is the author the local engine's captures carry.
	LocalAuthor = "human"
)

// ContentHash is sha256 over the 0x1f-joined canonical scalar form, themis's
// ContentHash. A field carrying 0x1f would collide the canonical form and is
// refused.
func ContentHash(value, dtype, lang string) (string, error) {
	hash, err := chaosid.ContentHashHex(value, dtype, lang)
	if err != nil {
		return "", &chaosdial.Error{
			Code: chaosdial.CodeBadResult, Violations: []any{},
			Msg: "local admit: a scalar field carrying 0x1f would collide the " +
				"canonical form — refused (themis ContentHash's own rule)",
		}
	}

	return hash, nil
}

// LocalDial is the desktop dial: reads and graph registration ride the same
// chaos door the live dial uses, pointed at the loopback chaosstore, and admit
// translates in-process and lands as one capture. The AdmitResult keeps the
// gate's shape: minted node tokens in batch order, the transaction, and no
// violations, because there is no court here: an engine refusal is a returned
// wire error, like any other store fault.
type LocalDial struct {
	*chaosdial.Live

	chaos  chaosdial.Caller
	author string
}

var (
	_ chaosdial.Dial         = (*LocalDial)(nil)
	_ chaosdial.PlacedReader = (*LocalDial)(nil)
)

// NewLocalDial dials the chaosstore at chaosURL.
func NewLocalDial(chaosURL string) *LocalDial {
	door := mcpclient.Dial(chaosURL, "chaos", nil,
		mcpclient.WithTransport(mcpclient.TransportREST),
		mcpclient.WithTimeout(localTimeout))

	return NewLocalDialOver(door, LocalAuthor)
}

// NewLocalDialOver is a LocalDial over a door already dialled, capturing as
// author.
func NewLocalDialOver(chaos chaosdial.Caller, author string) *LocalDial {
	direct := false
	live := chaosdial.NewLive(chaosdial.Options{
		ChaosURL: "local", ThemisURL: "local", Chaos: chaos, Themis: chaos,
		DirectCapture: &direct,
	})

	return &LocalDial{Live: live, chaos: chaos, author: author}
}

// Admit translates the batch and lands it as one capture.
func (d *LocalDial) Admit(
	ctx context.Context,
	ops []chaosdial.Op,
	scope string,
	expect []chaosdial.Expect,
) (chaosdial.AdmitResult, error) {
	plan, err := admitcapture.Translate(admitcapture.Request{
		Ops: chaosdial.CanonicalOps(ops), Scope: scope, Expect: chaosdial.ExpectMaps(expect), Author: d.author,
	})
	if err != nil {
		return chaosdial.AdmitResult{}, badResult("local admit: " + detailOf(err))
	}
	args := map[string]any{ops2: plan.Ops, "author": d.author}
	if len(plan.Expect) > 0 {
		args["expect"] = plan.Expect
	}
	reply, err := d.chaos.CallReply(ctx, "capture", args)
	if err != nil {
		return chaosdial.AdmitResult{}, captureFailure(err)
	}
	raw, err := captureBody(reply)
	if err != nil {
		return chaosdial.AdmitResult{}, err
	}
	out := chaosdial.AdmitResult{Admitted: true, Minted: []string{}, Violations: []any{}}
	results, _ := raw[results].([]any)
	for _, entry := range results {
		row, _ := entry.(map[string]any)
		if id, ok := row["id"].(string); ok && row["op"] == "createNode" {
			out.Minted = append(out.Minted, id)
		}
	}
	if n, ok := raw["tx"].(json.Number); ok {
		tx, err := n.Int64()
		if err == nil {
			out.Tx = &tx
		}
	}

	return out, nil
}

func captureFailure(err error) error {
	var tool *mcpclient.ToolError
	if !errors.As(err, &tool) {
		return fmt.Errorf("chaosdial.Caller.CallReply: %w", err)
	}
	if tool.Code == chaosdial.CodeConflict {
		return &chaosdial.Error{
			Code:       chaosdial.CodeConflict,
			Msg:        "local capture: conflict: " + tool.Detail,
			Violations: []any{},
		}
	}

	return &chaosdial.Error{
		Code:       chaosdial.CodeWireError,
		Msg:        "local capture: " + tool.Text,
		Violations: []any{},
	}
}

func badResult(msg string) error {
	return &chaosdial.Error{Code: chaosdial.CodeBadResult, Msg: msg, Violations: []any{}}
}

func detailOf(err error) string {
	if ref, ok := errors.AsType[result.RefusalError](err); ok {
		return ref.Detail
	}

	return err.Error()
}

// captureBody is a capture's answer as an object: structured content when the
// reply carries any, with a lone {result} envelope unwrapped, else the first
// text.
func captureBody(reply mcpclient.Reply) (map[string]any, error) {
	var raw []byte
	switch {
	case len(reply.Structured) > 0:
		raw = reply.Structured
	case len(reply.Texts) > 0 && reply.Texts[0] != "":
		raw = []byte(reply.Texts[0])
	}
	var val any
	if len(raw) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		err := dec.Decode(&val)
		if err != nil {
			return nil, fmt.Errorf("json.Decoder.Decode: %w", err)
		}
	}
	obj, _ := val.(map[string]any)
	if inner, ok := obj["result"]; ok && len(obj) == 1 {
		obj, _ = inner.(map[string]any)
	}
	if obj == nil {
		return nil, badResult("local admit: empty capture result")
	}

	return obj, nil
}
