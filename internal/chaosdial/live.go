package chaosdial

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"strconv"
	"strings"
	"time"

	"git.notusmi.com/rob/calliope/internal/instant"
	"git.notusmi.com/rob/stellar-core-go/admitcapture"
	"git.notusmi.com/rob/stellar-core-go/mcpclient"
	"git.notusmi.com/rob/stellar-core-go/result"
)

const (
	// DefaultThemisURL is where themis is dialled when nothing names it.
	DefaultThemisURL = "http://themis"
	// DefaultChaosURL is where chaos is dialled when nothing names it.
	DefaultChaosURL = "http://chaos"
	callTimeout     = 30 * time.Second
	// directAuthor is the author calliope's direct captures carry.
	directAuthor = "calliope"
)

// Environment names Live reads.
const (
	EnvChaosRESTURL   = "CALLIOPE_CHAOS_REST_URL"
	EnvThemisRESTURL  = "CALLIOPE_THEMIS_REST_URL"
	EnvDirectCapture  = "CALLIOPE_DIRECT_CAPTURE"
	directCaptureFlag = "on"
)

// Caller is one star's door: a verb called by name. *mcpclient.Client is one.
type Caller interface {
	CallReply(ctx context.Context, verb string, args map[string]any) (mcpclient.Reply, error)
}

// Options configure Live. Every field is optional.
type Options struct {
	// ThemisURL and ThemisRESTURL name themis; the REST URL wins. ChaosURL names
	// chaos. An empty field is unset.
	ThemisURL     string
	ThemisRESTURL string
	ChaosURL      string
	// DirectCapture, when set, decides whether admit writes by one chaos capture
	// as calliope and never calls themis. Unset, it is read from
	// CALLIOPE_DIRECT_CAPTURE=on, and only when neither ThemisURL nor ChaosURL
	// was passed, so a dial built for another engine never inherits the
	// cluster's flip.
	DirectCapture *bool
	// Lookup reads the environment; os.LookupEnv when nil.
	Lookup func(string) (string, bool)
	// Themis and Chaos replace the dialled doors; a test or a caller with its own
	// mTLS client passes one.
	Themis Caller
	Chaos  Caller
}

type endpoints struct {
	themis string
	chaos  string
	direct bool
}

// base trims a URL and drops its trailing slashes; blank is the fallback.
func base(url, fallback string) string {
	v := strings.TrimRight(strings.TrimSpace(url), "/")
	if v == "" {
		return fallback
	}

	return v
}

func (o Options) endpoints() endpoints {
	lookup := o.Lookup
	if lookup == nil {
		lookup = os.LookupEnv
	}
	env := func(name string) string {
		v, _ := lookup(name)

		return v
	}
	chaos := o.ChaosURL
	if chaos == "" && o.ThemisURL == "" {
		chaos = env(EnvChaosRESTURL)
	}
	themis := o.ThemisRESTURL
	if themis == "" {
		themis = o.ThemisURL
	}
	if themis == "" && o.ChaosURL == "" {
		themis = env(EnvThemisRESTURL)
	}
	direct := o.ThemisURL == "" && o.ChaosURL == "" && env(EnvDirectCapture) == directCaptureFlag
	if o.DirectCapture != nil {
		direct = *o.DirectCapture
	}

	return endpoints{
		themis: base(themis, DefaultThemisURL),
		chaos:  base(chaos, DefaultChaosURL),
		direct: direct,
	}
}

// Live is the live Dial: themis for writes, chaos for identity reads, both over
// their REST doors.
type Live struct {
	themis Caller
	chaos  Caller
	direct bool
}

// NewLive builds a Live dial.
func NewLive(opts Options) *Live {
	endpoints := opts.endpoints()
	live := &Live{themis: opts.Themis, chaos: opts.Chaos, direct: endpoints.direct}
	if live.themis == nil {
		live.themis = door(endpoints.themis, "themis")
	}
	if live.chaos == nil {
		live.chaos = door(endpoints.chaos, "chaos")
	}

	return live
}

func door(url, star string) *mcpclient.Client {
	return mcpclient.Dial(url, star, nil,
		mcpclient.WithTransport(mcpclient.TransportREST),
		mcpclient.WithTimeout(callTimeout))
}

var (
	_ Dial         = (*Live)(nil)
	_ PlacedReader = (*Live)(nil)
)

// decode reads JSON keeping numbers as json.Number so a blob id or a
// transaction never passes through a float.
func decode(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var val any
	err := dec.Decode(&val)
	if err != nil {
		return nil, fmt.Errorf("json.Decoder.Decode: %w", err)
	}

	return val, nil
}

// ShapeFromTexts is a tools/call result's payload from its text blocks, for a
// server that sends no structured content: one text is the document, several
// are one document each, none is nil.
func ShapeFromTexts(texts []string) (any, error) {
	switch len(texts) {
	case 0:
		return decode([]byte("null"))
	case 1:
		return decode([]byte(texts[0]))
	}
	out := make([]any, len(texts))
	for i, t := range texts {
		v, err := decode([]byte(t))
		if err != nil {
			return nil, err
		}
		out[i] = v
	}

	return out, nil
}

// unwrapResult is the {result} envelope's content when that is the object's only
// key, else the value itself.
func unwrapResult(val any) any {
	if m, ok := val.(map[string]any); ok && len(m) == 1 {
		if inner, ok := m[result2]; ok {
			return inner
		}
	}

	return val
}

// refusal is a star's refusal as the REST door wrote it.
func refusal(err error) (*mcpclient.ToolError, bool) {
	if tool, ok := errors.AsType[*mcpclient.ToolError](err); ok {
		return tool, true
	}

	return nil, false
}

// Admit lands the batch by themis admit, or by one chaos capture when the direct
// flag is on.
func (l *Live) Admit(ctx context.Context, ops []Op, scope string, expect []Expect) (AdmitResult, error) {
	if l.direct {
		return l.admitDirect(ctx, ops, scope, expect)
	}
	args := map[string]any{ops2: ops, scope2: scope}
	if len(expect) > 0 {
		args["expect"] = expect
	}
	reply, err := l.themis.CallReply(ctx, "admit", args)
	if err != nil {
		return AdmitResult{}, callError("admit", err)
	}
	body, err := replyBody(reply)
	if err != nil {
		return AdmitResult{}, err
	}
	raw := objectOf(body)
	if raw == nil {
		return AdmitResult{}, newError(CodeBadResult, "admit: empty result")
	}

	return admitResultOf(raw), nil
}

func admitResultOf(raw map[string]any) AdmitResult {
	out := AdmitResult{Minted: []string{}, Violations: []any{}}
	switch {
	case raw[admitted] != nil:
		out.Admitted, _ = raw[admitted].(bool)
	case raw["ok"] != nil:
		out.Admitted, _ = raw["ok"].(bool)
	}
	for _, m := range listOf(raw[minted2]) {
		out.Minted = append(out.Minted, asStr(m))
	}
	if v := listOf(raw["violations"]); v != nil {
		out.Violations = v
	}
	if tx, ok := intOf(raw["tx"]); ok {
		out.Tx = &tx
	}

	return out
}

func callError(verb string, err error) error {
	tool, ok := refusal(err)
	if !ok {
		return fmt.Errorf("chaosdial.Caller.CallReply: %w", err)
	}
	if tool.Code == CodeConflict {
		return newError(CodeConflict, fmt.Sprintf("%s: conflict: %s", verb, tool.Detail))
	}

	return newError(CodeWireError, fmt.Sprintf("%s: %s", verb, tool.Text))
}

// replyBody is a call's answer boxed so a null answer is still an answer:
// structured content when it carries one, else the first text.
func replyBody(reply mcpclient.Reply) (any, error) {
	if len(reply.Structured) != 0 {
		v, err := decode(reply.Structured)
		if err != nil {
			return nil, err
		}
		if v != nil {
			return unwrapResult(v), nil
		}
	}
	if len(reply.Texts) == 0 || reply.Texts[0] == "" {
		return decode([]byte("null"))
	}

	return decode([]byte(reply.Texts[0]))
}

func objectOf(v any) map[string]any {
	m, _ := v.(map[string]any)

	return m
}

func listOf(v any) []any {
	l, _ := v.([]any)

	return l
}

func intOf(v any) (int64, bool) {
	number, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := strconv.ParseInt(number.String(), 10, 64)
	if err == nil {
		return i, true
	}
	f, err := number.Float64()
	if err != nil {
		return 0, false
	}

	return int64(f), true
}

func emptyIfNil(s []string) []string {
	if s == nil {
		return []string{}
	}

	return s
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}

	return s
}

// FindByName is the node tokens of (kind, label); anything but a list of tokens
// answers empty.
func (l *Live) FindByName(ctx context.Context, kind, label string) ([]string, error) {
	raw, err := l.chaosRPC(ctx, "find_by_name", map[string]any{kind2: kind, label2: label})
	if err != nil {
		return nil, err
	}

	return tokensOf(raw), nil
}

// edgeOps are the results of a capture that are not a created node.
func edgeOps() map[string]struct{} {
	return map[string]struct{}{addedge: {}, removeedge: {}, "relabel": {}}
}

// ResolveNodes maps node tokens to their labels.
func (l *Live) ResolveNodes(ctx context.Context, tokens []string) (map[string]string, error) {
	raw, err := l.chaosRPC(ctx, "resolve_nodes", map[string]any{"hashes": emptyIfNil(tokens)})
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for k, v := range objectOf(raw) {
		out[k] = asStr(v)
	}

	return out, nil
}

// mintedOf is the node tokens a capture created, in batch order. Edge and
// dictionary echoes are not nodes; a top-level admit-shaped minted list is the
// fallback when the reply carries no results.
func mintedOf(raw map[string]any) []string {
	if results, ok := raw[results2].([]any); ok {
		kept := make([]any, 0, len(results))
		for _, entry := range results {
			if row, ok := entry.(map[string]any); ok {
				if _, echo := edgeOps()[asStr(row["op"])]; echo {
					continue
				}
			}
			kept = append(kept, entry)
		}
		answer := admitcapture.Reply(map[string]any{results2: kept}, nil)
		items := listOf(answer[minted2])
		minted := make([]string, 0, len(items))
		for _, m := range items {
			minted = append(minted, asStr(m))
		}

		return minted
	}
	items := listOf(raw[minted2])
	minted := make([]string, 0, len(items))
	for _, m := range items {
		minted = append(minted, asStr(m))
	}

	return minted
}

func detailOf(err error) string {
	if ref, ok := errors.AsType[result.RefusalError](err); ok {
		return ref.Detail
	}

	return err.Error()
}

// leniently is ops with each typed literal in the spelling calliope accepts
// (an offset with no colon, a fraction of any length) rewritten to the
// canonical form admitcapture reads. An op with a naive policy is left to the
// policy.
func leniently(ops []Op) []map[string]any {
	out := make([]map[string]any, len(ops))
	for idx, operation := range ops {
		out[idx] = operation
		literal, isString := operation[toLiteral].(string)
		dtype, _ := operation[dtype].(string)
		if !isString || dtype == "" || asStr(operation["naive"]) != "" {
			continue
		}
		var canonical string
		var found bool
		switch dtype {
		case instant.DtypeInstant:
			canonical, found = instant.CanonicalInstant(literal)
		case instant.DtypeWallclock:
			canonical, found = instant.CanonicalWallclock(literal)
		}
		if !found || canonical == literal {
			continue
		}
		copied := make(map[string]any, len(operation))
		maps.Copy(copied, operation)
		copied[toLiteral] = canonical
		out[idx] = copied
	}

	return out
}

func expectMaps(expect []Expect) []map[string]any {
	if len(expect) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(expect))
	for _, e := range expect {
		entry := map[string]any{"s": e.S, "predicate": e.Predicate, "held": heldMaps(e.Held)}
		if e.G != nil {
			entry["g"] = *e.G
		}
		out = append(out, entry)
	}

	return out
}

func heldMaps(held []Held) any {
	if held == nil {
		return nil
	}
	out := make([]any, 0, len(held))
	for _, item := range held {
		entry := map[string]any{}
		setIfSet(entry, "literal", item.Literal)
		setIfSet(entry, "node", item.Node)
		setIfSet(entry, "$blob", item.Blob)
		if item.Dtype != "" {
			entry["dtype"] = item.Dtype
		}
		if item.Lang != "" {
			entry["lang"] = item.Lang
		}
		out = append(out, entry)
	}

	return out
}

func setIfSet(entry map[string]any, key string, value *string) {
	if value != nil {
		entry[key] = *value
	}
}

// ResolveNodeRefs is the node dictionary's rows for these refs, keyed by token.
func (l *Live) ResolveNodeRefs(ctx context.Context, tokens []string) (map[string]NodeRefRow, error) {
	raw, err := l.chaosRPC(ctx, resolveNodeRefs, map[string]any{"tokens": emptyIfNil(tokens)})
	if err != nil {
		return nil, err
	}
	out := map[string]NodeRefRow{}
	for k, v := range objectOf(raw) {
		if row, ok := v.(map[string]any); ok {
			out[k] = refRow(row)
		}
	}

	return out, nil
}

func tokensOf(raw any) []string {
	rows, ok := ChaosRows(raw)
	out := []string{}
	if !ok {
		return out
	}
	for _, r := range rows {
		if t := asStr(r); IsNodeToken(t) {
			out = append(out, t)
		}
	}

	return out
}

// ResolveRefsEcho is resolve_node_refs with missing_ok: rows in input order.
func (l *Live) ResolveRefsEcho(ctx context.Context, refs []string) (RefsEcho, error) {
	raw, err := l.chaosRPC(ctx, resolveNodeRefs, map[string]any{"tokens": emptyIfNil(refs), "missing_ok": true})
	if err != nil {
		return RefsEcho{}, err
	}
	shaped := objectOf(raw)
	rows, rowsOK := shaped[refs2].([]any)
	missing, missingOK := shaped[missing].([]any)
	if !rowsOK || !missingOK {
		return RefsEcho{}, newError(CodeBadResult, "resolve_node_refs: missing_ok answered no {refs, missing}")
	}
	out := RefsEcho{Refs: []NodeRefRow{}, Missing: []string{}}
	for _, r := range rows {
		if row, ok := r.(map[string]any); ok {
			echoed := refRow(row)
			echoed.Ref = asStr(row[ref])
			out.Refs = append(out.Refs, echoed)
		}
	}
	for _, m := range missing {
		out.Missing = append(out.Missing, asStr(m))
	}

	return out, nil
}

// refRow is a wire row as a NodeRefRow: ref, location and owner only when a
// string.
func refRow(row map[string]any) NodeRefRow {
	out := NodeRefRow{Label: asStr(row[label2]), Kind: asStr(row[kind2])}
	if s, ok := row[ref].(string); ok {
		out.Ref = s
	}
	if s, ok := row["location"].(string); ok {
		out.Location = s
	}
	if s, ok := row["owner"].(string); ok {
		out.Owner = s
	}

	return out
}

// FindByValue is the indexed literal point lookup.
func (l *Live) FindByValue(ctx context.Context, scope, predicate, value string) ([]string, error) {
	raw, err := l.chaosRPC(ctx, "find_by_value", map[string]any{graph2: scope, predicate2: predicate, value2: value})
	if err != nil {
		return nil, err
	}

	return tokensOf(raw), nil
}

// Edges is the node's outbound edges.
func (l *Live) Edges(ctx context.Context, token string) ([]NodeEdge, error) {
	raw, err := l.chaosRPC(ctx, materializeEdges, map[string]any{node2: token})
	if err != nil {
		return nil, err
	}
	out := []NodeEdge{}
	for _, e := range listOf(objectOf(raw)[edges]) {
		row := objectOf(e)
		isNode := row[isNode] == true
		out = append(out, NodeEdge{
			Predicate: asStr(row[predicate2]), Value: asStr(row[value2]),
			IsNode: isNode, Domain: domainOf(row, isNode),
		})
	}

	return out, nil
}

// PlacedEdges is every current outbound fact of a node with its scope.
func (l *Live) PlacedEdges(ctx context.Context, token string) ([]PlacedEdge, error) {
	raw, err := l.chaosRPC(ctx, materializeEdges, map[string]any{node2: token, "full": true})
	if err != nil {
		return nil, err
	}
	out := []PlacedEdge{}
	for _, e := range listOf(objectOf(raw)[edges]) {
		row := objectOf(e)
		isNode := row[isNode] == true
		out = append(out, PlacedEdge{
			Subject: token, Predicate: asStr(row[predicate2]), Value: asStr(row[value2]),
			IsNode: isNode, Domain: domainOf(row, isNode), Graph: PlacedGraph(asStr(row[graph2])),
		})
	}

	return out, nil
}

func domainOf(row map[string]any, isNode bool) string {
	switch {
	case asStr(row["domain"]) == DomainBlob:
		return DomainBlob
	case isNode:
		return DomainNode
	}

	return DomainScalar
}

// Referrers is every current inbound node fact onto a node with its scope.
func (l *Live) Referrers(ctx context.Context, token string) ([]PlacedEdge, error) {
	raw, err := l.chaosRPC(ctx, "quads_to", map[string]any{"objects": []string{token}, "full": true})
	if err != nil {
		return nil, err
	}
	rows, _ := ChaosRows(raw)
	out := []PlacedEdge{}
	for _, r := range rows {
		row := objectOf(r)
		if asStr(row[oDomain]) != DomainNode || asStr(row["o"]) != token {
			continue
		}
		out = append(out, PlacedEdge{
			Subject: asStr(row["s"]), Predicate: asStr(row[predicate2]), Value: token,
			IsNode: true, Domain: DomainNode, Graph: PlacedGraph(asStr(row["g"])),
		})
	}

	return out, nil
}

// RegisterGraph is chaos register_graph, an identity op on the chaos door.
func (l *Live) RegisterGraph(ctx context.Context, name string) error {
	_, err := l.chaosRPC(ctx, "register_graph", map[string]any{graph2: name, "name": name, author: directAuthor})

	return err
}

// QuadsFrom is the raw quads of subjects; only rows of four columns are kept.
func (l *Live) QuadsFrom(
	ctx context.Context,
	subjects []string,
	asOfTx *int64,
	predicateNames []string,
	graph string,
) ([]QuadRow, error) {
	var asOf any
	if asOfTx != nil {
		asOf = *asOfTx
	}
	var predicates any
	if predicateNames != nil {
		predicates = predicateNames
	}
	raw, err := l.chaosRPC(ctx, "quads_from", map[string]any{
		subjects2: emptyIfNil(subjects), "as_of_tx": asOf, "predicates": predicates, graph2: nilIfEmpty(graph),
	})
	if err != nil {
		return nil, err
	}
	rows, _ := ChaosRows(raw)
	out := []QuadRow{}
	for _, r := range rows {
		if row := listOf(r); len(row) >= minRowCols {
			out = append(out, QuadRow{S: asStr(row[0]), P: asStr(row[1]), O: asStr(row[2]), G: asStr(row[3])})
		}
	}

	return out, nil
}

// ResolveScalars maps scalar content-hashes back to their values; it asks
// nothing for no hashes.
func (l *Live) ResolveScalars(ctx context.Context, hashes []string) (map[string]string, error) {
	out := map[string]string{}
	if len(hashes) == 0 {
		return out, nil
	}
	raw, err := l.chaosRPC(ctx, "resolve_scalars", map[string]any{"hashes": hashes})
	if err != nil {
		return nil, err
	}
	for k, v := range objectOf(raw) {
		out[k] = asStr(v)
	}

	return out, nil
}

// History is the transactions touching subjects and the nodes they follow.
func (l *Live) History(ctx context.Context, subjects, follow []string, graph string) ([]HistoryEntry, error) {
	raw, err := l.chaosRPC(ctx, "history", map[string]any{
		subjects2: emptyIfNil(subjects), "follow": emptyIfNil(follow), graph2: nilIfEmpty(graph),
	})
	if err != nil {
		return nil, err
	}
	out := []HistoryEntry{}
	for _, t := range listOf(objectOf(raw)["transactions"]) {
		row := objectOf(t)
		entry := HistoryEntry{Author: asStr(row[author]), Note: asStr(row[note])}
		if tx, ok := intOf(row["tx"]); ok {
			entry.Tx = tx
		} else {
			f, parseErr := strconv.ParseFloat(asStr(row["tx"]), 64)
			if parseErr == nil {
				entry.Tx = int64(f)
			}
		}
		if at := row["at"]; at != nil {
			if text, ok := instant.AsDateTime(asStr(at)); ok {
				entry.At = &text
			}
		}
		out = append(out, entry)
	}

	return out, nil
}

// HeldBlobs is every blob id this graph's facts log names; a malformed report
// is a bad_result, so a caller never mistakes it for an empty census.
func (l *Live) HeldBlobs(ctx context.Context, graph string) ([]string, error) {
	raw, err := l.chaosRPC(ctx, "held_blobs", map[string]any{graph2: nilIfEmpty(graph)})
	if err != nil {
		return nil, err
	}
	held, ok := objectOf(raw)[held].([]any)
	if !ok {
		return nil, newError(CodeBadResult, "held_blobs: malformed report")
	}
	out := make([]string, len(held))
	for i, h := range held {
		out[i] = asStr(h)
	}

	return out, nil
}

// chaosRPC is one chaos call on its REST face: a {result} envelope unwrapped,
// text blocks parsed when no structured body rode, a conflict refusal typed. A
// failure that is not a star's refusal is returned as it came.
func (l *Live) chaosRPC(ctx context.Context, verb string, args map[string]any) (any, error) {
	reply, err := l.chaos.CallReply(ctx, verb, args)
	if err != nil {
		return nil, callError(verb, err)
	}
	if len(reply.Structured) == 0 {
		return ShapeFromTexts(reply.Texts)
	}
	v, err := decode(reply.Structured)
	if err != nil {
		return nil, err
	}

	return unwrapResult(v), nil
}

// admitDirect is Admit as one chaos capture (CALLIOPE_DIRECT_CAPTURE). The
// reply keeps admit's shape for callers: a definite refusal is Admitted false
// with one violation (callers read Violations or raise admit_refused); a failed
// expectation is a returned conflict; every other failure (transport, timeout,
// 5xx, a store fault wearing capture_refused) is in doubt and is returned
// untouched, since the write may have landed: it is never a refusal.
func (l *Live) admitDirect(ctx context.Context, ops []Op, scope string, expect []Expect) (AdmitResult, error) {
	plan, err := admitcapture.Translate(admitcapture.Request{
		Ops:    leniently(ops),
		Scope:  scope,
		Expect: expectMaps(expect),
		Author: directAuthor,
	})
	if err != nil {
		return AdmitResult{}, newError(CodeBadResult, "direct capture: "+detailOf(err))
	}
	args := map[string]any{ops2: plan.Ops, author: directAuthor}
	if len(plan.Expect) > 0 {
		args["expect"] = plan.Expect
	}
	if who := OnBehalfOf(ctx); who != "" {
		args["on_behalf_of"] = who
	}
	reply, err := l.chaos.CallReply(ctx, "capture", args)
	if err != nil {
		return captureFailure(err)
	}
	body, err := replyBody(reply)
	if err != nil {
		return AdmitResult{}, err
	}
	raw := objectOf(body)
	if raw == nil {
		return AdmitResult{}, newError(CodeBadResult, "capture: empty result")
	}
	out := AdmitResult{Admitted: true, Minted: mintedOf(raw), Violations: []any{}}
	if tx, ok := intOf(raw["tx"]); ok {
		out.Tx = &tx
	}

	return out, nil
}

func captureFailure(err error) (AdmitResult, error) {
	tool, ok := refusal(err)
	if !ok {
		return AdmitResult{}, fmt.Errorf("chaosdial.Caller.CallReply: %w", err)
	}
	if tool.Code == CodeConflict {
		return AdmitResult{}, newError(CodeConflict, "capture: conflict: "+tool.Detail)
	}
	answer := admitcapture.Reply(nil, err)
	if _, inDoubt := answer["error"]; inDoubt {
		return AdmitResult{}, newError(CodeWireError, "capture: "+tool.Text)
	}
	violations, _ := answer["violations"].([]any)

	return AdmitResult{Admitted: false, Minted: []string{}, Violations: violations}, nil
}

const minRowCols = 4
