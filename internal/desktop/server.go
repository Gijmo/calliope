package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"

	"git.notusmi.com/rob/calliope/internal/tree"
)

// EngineState is the engine's boot lifecycle as /health reports it.
type EngineState string

// The states of the engine.
const (
	EngineBooting EngineState = "booting"
	EngineReady   EngineState = "ready"
	EngineFailed  EngineState = "failed"
)

// EnginePorts are the loopback ports of the engine's children.
type EnginePorts struct {
	PG    int `json:"pg"`
	Chaos int `json:"chaos"`
}

// Backend is the sidecar's live view of the engine, read per request.
type Backend interface {
	State() EngineState
	// Ports is the engine's ports, nil until its children are up.
	Ports() *EnginePorts
	// Ready waits until the store is servable, or answers why the boot failed;
	// ctx ends the wait.
	Ready(ctx context.Context) (*Store, error)
	// Root is the served directory.
	Root() string
}

type health struct {
	OK          bool         `json:"ok"`
	Root        string       `json:"root"`
	Backend     string       `json:"backend"`
	Engine      EngineState  `json:"engine"`
	EnginePorts *EnginePorts `json:"engine_ports"`
}

// NewHandler is the sidecar's HTTP face: GET /health, POST /body, CORS preflights
// and nothing else. Every answer is JSON.
func NewHandler(backend Backend) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		cors := corsHeaders(req)
		switch {
		case req.Method == http.MethodOptions:
			setHeaders(writer, cors)
			writer.WriteHeader(http.StatusNoContent)
		case req.URL.Path == "/health" && req.Method == http.MethodGet:
			state := backend.State()
			writeJSON(writer, cors, http.StatusOK, health{
				OK: state != EngineFailed, Root: backend.Root(), Backend: "engine", Engine: state, EnginePorts: backend.Ports(),
			})
		case req.URL.Path == "/body" && req.Method == http.MethodPost:
			serveBody(writer, req, backend, cors)
		default:
			writeJSON(writer, cors, http.StatusNotFound, map[string]string{"error": "not found"})
		}
	})
}

func serveBody(writer http.ResponseWriter, req *http.Request, b Backend, cors map[string]string) {
	store, err := b.Ready(req.Context())
	if err == nil {
		var body any
		body, err = readJSON(req)
		if err == nil {
			var result any
			result, err = dispatch(req.Context(), store, body)
			if err == nil {
				writeJSON(writer, cors, http.StatusOK, result)

				return
			}
		}
	}
	if req.Context().Err() != nil {
		return
	}
	writeJSON(writer, cors, statusFor(err), map[string]string{"error": err.Error()})
}

// corsHeaders: the Tauri webview is a foreign origin to this loopback server,
// and its JSON POSTs preflight. The requesting origin is echoed rather than *:
// WebView2's local-network-access check refuses a wildcard preflight to
// 127.0.0.1, and asks for Access-Control-Allow-Private-Network on the same
// preflight. The server is loopback-only and takes no credentials, so echoing
// any origin grants nothing a wildcard did not.
func corsHeaders(req *http.Request) map[string]string {
	origin := req.Header.Get("Origin")
	allow := "*"
	if origin != "" {
		allow = origin
	}
	handler := map[string]string{
		"Access-Control-Allow-Origin":  allow,
		"Access-Control-Allow-Methods": "GET, POST, OPTIONS",
		"Access-Control-Allow-Headers": "content-type",
		"Vary":                         "Origin",
	}
	if origin != "" {
		handler["Access-Control-Allow-Credentials"] = true2
	}
	if req.Header.Get("Access-Control-Request-Private-Network") == true2 {
		handler["Access-Control-Allow-Private-Network"] = true2
	}

	return handler
}

func setHeaders(w http.ResponseWriter, h map[string]string) {
	for k, v := range h {
		w.Header().Set(k, v)
	}
}

func writeJSON(writer http.ResponseWriter, cors map[string]string, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	if err != nil {
		status = http.StatusInternalServerError
		buf.Reset()
		buf.WriteString(`{"error":"encode failed"}`)
	}
	setHeaders(writer, cors)
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_, _ = writer.Write(bytes.TrimRight(buf.Bytes(), "\n"))
}

// statusFor is the HTTP status of a refusal: stale_section conflicts, a bad path,
// file, verb or request is the caller's, everything else is the server's.
func statusFor(err error) int {
	var ref *RefusalError
	if !errors.As(err, &ref) {
		return http.StatusInternalServerError
	}
	switch ref.Code {
	case CodeStaleSection:
		return http.StatusConflict
	case CodeInvalidPath, CodeUnsupportedFile, CodeUnsupportedVerb, CodeBadRequest:
		return http.StatusBadRequest
	}

	return http.StatusInternalServerError
}

// readJSON is the request body as decoded JSON; a blank body is an empty object.
func readJSON(r *http.Request) (any, error) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, fmt.Errorf("io.ReadAll: %w", err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	var val any
	err = json.Unmarshal(raw, &val)
	if err != nil {
		return nil, fmt.Errorf("json.Unmarshal: %w", err)
	}

	return val, nil
}

// convert re-reads a decoded JSON value as a typed one; a value of the wrong
// shape is a bad request.
func convert(v any, into any) error {
	raw, err := json.Marshal(v)
	if err == nil {
		err = json.Unmarshal(raw, into)
	}
	if err != nil {
		return refuse(CodeBadRequest, err.Error())
	}

	return nil
}

func strArg(args map[string]any, key string) string {
	s, _ := args[key].(string)

	return s
}

// limitOf is a JSON number as a count, truncated toward zero and held within
// 32 bits.
func limitOf(v float64) int {
	return int(math.Max(math.Min(math.Trunc(v), math.MaxInt32), math.MinInt32))
}

func dispatch(ctx context.Context, store *Store, body any) (any, error) {
	envelope, _ := body.(map[string]any)
	verb, isString := envelope["verb"].(string)
	if !isString {
		return nil, refuse(CodeBadRequest, "expected {verb, args}.")
	}
	args, _ := envelope["args"].(map[string]any)
	run, known := verbTable()[verb]
	if !known {
		return nil, refuse(CodeUnsupportedVerb, verb)
	}

	return run(ctx, store, strArg(args, nodeID), args)
}

type verbFunc func(ctx context.Context, store *Store, nodeID string, args map[string]any) (any, error)

func verbTable() map[string]verbFunc {
	return map[string]verbFunc{
		readBody: func(ctx context.Context, store *Store, nodeID string, _ map[string]any) (any, error) {
			return ReadBody(ctx, store, nodeID)
		},
		"write_body":    writeBodyVerb,
		applySectionOps: applySectionOpsVerb,
		"read_body_revisions": func(ctx context.Context, store *Store, nodeID string, args map[string]any) (any, error) {
			var limit *int
			if n, ok := args["limit"].(float64); ok {
				l := limitOf(n)
				limit = &l
			}

			return ReadBodyRevisions(ctx, store, nodeID, limit)
		},
		"read_body_at": func(ctx context.Context, store *Store, nodeID string, args map[string]any) (any, error) {
			return ReadBodyAt(ctx, store, nodeID, strArg(args, "revision"))
		},
		"copy_reference": func(ctx context.Context, store *Store, nodeID string, _ map[string]any) (any, error) {
			return copyReference(ctx, store, nodeID)
		},
		"list_tags": func(ctx context.Context, store *Store, _ string, _ map[string]any) (any, error) {
			return store.ListTags(ctx)
		},
		"list_by_tag": func(ctx context.Context, store *Store, _ string, args map[string]any) (any, error) {
			return store.ListByTag(ctx, strArg(args, "tag"))
		},
		"mentions": mentionsVerb,
		"search":   searchVerb,
	}
}

func writeBodyVerb(ctx context.Context, store *Store, nodeID string, args map[string]any) (any, error) {
	var sections []tree.SectionInput
	err := convert(args[sections2], &sections)
	if err != nil {
		return nil, err
	}

	return WriteBody(ctx, store, nodeID, sections)
}

func applySectionOpsVerb(ctx context.Context, store *Store, nodeID string, args map[string]any) (any, error) {
	var ops []WireSectionOp
	err := convert(args[ops2], &ops)
	if err != nil {
		return nil, err
	}

	return ApplySectionOps(ctx, store, nodeID, ops)
}

func mentionsVerb(ctx context.Context, store *Store, _ string, args map[string]any) (any, error) {
	id := strArg(args, "id")
	if strings.TrimSpace(id) == "" {
		return nil, refuse(CodeBadRequest, "mentions needs a node id.")
	}

	return store.Mentions(ctx, id)
}

func searchVerb(ctx context.Context, store *Store, _ string, args map[string]any) (any, error) {
	query := strArg(args, "query")
	if strings.TrimSpace(query) == "" {
		return nil, refuse(CodeBadRequest, "search needs a non-empty query.")
	}
	k, _ := args["k"].(float64)

	return store.Search(ctx, query, strArg(args, "scope"), limitOf(k))
}

// copyReference is copy_reference for a path-addressed node: the compound form
// with the path as its id half. The node is read first, so a path that escapes
// the root or is no body is refused like every verb.
func copyReference(ctx context.Context, store *Store, nodeID string) (any, error) {
	_, err := ReadBody(ctx, store, nodeID)
	if err != nil {
		return nil, err
	}
	ref := FormatCompoundReference(titleOf(nodeID), nodeID)
	ref.AddressForm = "path"

	return ref, nil
}
