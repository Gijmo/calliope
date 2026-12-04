package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"

	"git.notusmi.com/rob/stellar-core-go/mcpserve"
	"git.notusmi.com/rob/stellar-core-go/mcpserve/rest"
	"git.notusmi.com/rob/stellar-core-go/witness"
)

// doorOptions are the REST door's options: what /openapi.json is built from, so
// the committed openapi.json (TestOpenAPI) is held to the same document.
func doorOptions() rest.Options {
	return rest.Options{Star: Star, SoleListener: true}
}

// mountDoor arms the server (the witness on the dispatcher, the coverage gauge
// on the registry /metrics serves) and serves its verbs over REST on the REST
// door, STELLAR_REST_PLAINTEXT_PORT, calliope's only listener. wrap, when set,
// runs every request first: the authorship gate. An error means calliope
// refuses to start. The closer runs when ctx ends. The bare /v1 is no route: it
// answers the mux's plain 404 where the door's /v1/ subtree would redirect it.
func mountDoor(ctx context.Context, mux *http.ServeMux, server *mcp.Server, reg prometheus.Registerer, brokers []string, getenv func(string) string, gate *actGate) error {
	if err := mcpserve.Arm(ctx, server, mcpserve.DoorOpts{
		Star: Star, Brokers: brokers, Registerer: reg, InputSchemaMode: mcpserve.InputSchemaOff,
	}); err != nil {
		return err
	}
	mux.Handle("/v1", http.HandlerFunc(http.NotFound))
	opts := doorOptions()
	opts.Getenv = getenv
	opts.Registerer = reg
	wrap := func(next http.Handler) http.Handler { return edge(statusOfRefusal(refuseNonObjectBody(next))) }
	if gate != nil {
		wrap = func(next http.Handler) http.Handler {
			return edge(statusOfRefusal(gate.wrap(refuseNonObjectBody(next))))
		}
	}
	closeREST, err := rest.MountWitnessed(ctx, mux, server, nil, reg, rest.WitnessedOptions{
		Options: withWrap(opts, wrap), Brokers: brokers,
	})
	if err != nil {
		return err
	}
	context.AfterFunc(ctx, closeREST)
	return nil
}

func withWrap(o rest.Options, wrap func(http.Handler) http.Handler) rest.Options {
	o.Wrap = wrap
	return o
}

// statusOfRefusal gives a verb's refusal the status its code carries
// (bad_args 400, not_found 404, denied 403, any other 422): the adapter reads
// the code off a JSON text, and calliope's refusals are "code: detail" beside a
// structured {code, detail}.
func statusOfRefusal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := &refusalWriter{ResponseWriter: w}
		next.ServeHTTP(rw, r)
		if rw.pending {
			w.WriteHeader(rw.status)
		}
	})
}

type refusalWriter struct {
	http.ResponseWriter
	status  int
	pending bool
}

func (w *refusalWriter) WriteHeader(code int) {
	if code == http.StatusUnprocessableEntity && strings.HasPrefix(w.Header().Get("Content-Type"), rest.ResultEnvelopeType) {
		w.status, w.pending = code, true
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *refusalWriter) Write(b []byte) (int, error) {
	if w.pending {
		w.pending = false
		code := w.status
		var env struct {
			Structured struct {
				Code string `json:"code"`
			} `json:"structuredContent"`
		}
		if json.Unmarshal(b, &env) == nil && env.Structured.Code != "" {
			code = rest.RefusalStatus(env.Structured.Code)
		}
		w.ResponseWriter.WriteHeader(code)
	}
	return w.ResponseWriter.Write(b)
}

func (w *refusalWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// edge is what the door answers before a verb or the gate is reached: it names
// the caller's peer on the context the witness reads, and refuses a query repo.
func edge(next http.Handler) http.Handler {
	return witness.PeerContext(refuseQueryRepo(next))
}

// refuseNonObjectBody refuses a body that is valid JSON and not an object with
// the sentence the fleet's callers read; a body that is not JSON at all is the
// adapter's to refuse.
func refuseNonObjectBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || (r.Method != http.MethodPost && r.Method != http.MethodDelete) || !strings.HasPrefix(r.URL.Path, "/v1/") {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), r.Body))
		if err != nil || len(body) > maxBody {
			next.ServeHTTP(w, r)
			return
		}
		trimmed := bytes.TrimSpace(body)
		var obj map[string]json.RawMessage
		if len(trimmed) > 0 && json.Valid(trimmed) && (json.Unmarshal(trimmed, &obj) != nil || obj == nil) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Star", Star)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":"bad_args","detail":"the body is not a JSON object"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// refuseQueryRepo refuses a repo named in a query string: repo is an
// authorization argument, read from the path (/v1/file_revisions/repo/{repo})
// and nowhere else.
func refuseQueryRepo(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/file_revisions" && r.URL.Query().Has("repo") {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Star", Star)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":"bad_args","detail":"repo is an authorization argument and is never read from the query string"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// unvaried serves next without the Vary header its negotiation adds: /metrics
// answers one text form.
func unvaried(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&varyless{ResponseWriter: w}, r)
	})
}

type varyless struct{ http.ResponseWriter }

func (w *varyless) WriteHeader(code int) {
	w.Header().Del("Vary")
	w.ResponseWriter.WriteHeader(code)
}

func (w *varyless) Write(b []byte) (int, error) {
	w.Header().Del("Vary")
	return w.ResponseWriter.Write(b)
}
