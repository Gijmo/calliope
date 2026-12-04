package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"

	"git.notusmi.com/rob/stellar-core-go/mcpserve"
	"git.notusmi.com/rob/stellar-core-go/mcpserve/rest"
)

// doorOptions are the REST door's options: what /openapi.json is built from, so
// the committed openapi.json (TestOpenAPI) is held to the same value.
func doorOptions() rest.Options {
	return rest.Options{Star: Star, SoleListener: true}
}

// mountDoor arms the server (the witness on the dispatcher, the coverage gauge
// on the registry /metrics serves) and serves its verbs over REST on the REST
// door, STELLAR_REST_PLAINTEXT_PORT, calliope's only listener. wrap, when set,
// runs every request first: the authorship gate. An error means calliope
// refuses to start. The closer runs when ctx ends.
func mountDoor(ctx context.Context, mux *http.ServeMux, server *mcp.Server, reg prometheus.Registerer, brokers []string, getenv func(string) string, gate *actGate) error {
	if err := mcpserve.Arm(ctx, server, mcpserve.DoorOpts{
		Star: Star, Brokers: brokers, Registerer: reg, InputSchemaMode: mcpserve.InputSchemaOff,
	}); err != nil {
		return err
	}
	opts := doorOptions()
	opts.Getenv = getenv
	opts.Registerer = reg
	wrap := func(next http.Handler) http.Handler { return refuseQueryRepo(statusOfRefusal(next)) }
	if gate != nil {
		wrap = func(next http.Handler) http.Handler { return refuseQueryRepo(statusOfRefusal(gate.wrap(next))) }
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
