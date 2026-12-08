package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/stellar-core-go/caller"
)

const (
	maxBody        = 8 << 20
	spentJtiTTL    = 300 * time.Second
	toolPrefix     = "calliope_"
	maxSubject     = 256
	spiffeScheme   = "spiffe://"
	liveSuffix     = "/live"
	verbPathPrefix = "/v1/"
)

var subjectPath = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)

// actGate is the authorship gate: charon's act assertion when the waypoint
// verified one, else the waypoint-verified human caller. It answers who a note
// write is for, on the request's context, and never checks a signature.
type actGate struct {
	jti         notes.JtiStore
	trustDomain string
}

func refusal(w http.ResponseWriter, e *notes.ActRefusalError) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Star", Star)
	w.WriteHeader(e.Status)
	_, _ = w.Write([]byte(`{"code":` + chaosdial.JSONText(e.Code) + `,"detail":` + chaosdial.JSONText(e.Detail) + `}`))
}

func invalid(detail string) *notes.ActRefusalError {
	return &notes.ActRefusalError{Status: http.StatusUnauthorized, Code: notes.CodeActInvalid, Detail: detail}
}

// verbOf is write_container of /v1/write_container, delete_note of
// /v1/delete_note/live.
func verbOf(path string) string {
	rest := strings.TrimPrefix(path, verbPathPrefix)
	verb, _, _ := strings.Cut(rest, "/")

	return verb
}

func isWrite(r *http.Request) bool {
	return (r.Method == http.MethodPost || r.Method == http.MethodDelete) && notes.WriteVerbPaths().Has(r.URL.Path)
}

// assembled is the arguments the adapter will assemble for path from body: the
// /live path injects dry_run:false, and a body that contradicts it is refused.
func assembled(path string, body []byte) (json.RawMessage, bool) {
	args := map[string]any{}
	if len(bytes.TrimSpace(body)) != 0 {
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		var parsed any
		err := dec.Decode(&parsed)
		if err != nil || dec.More() {
			return nil, false
		}
		obj, ok := parsed.(map[string]any)
		if !ok {
			return nil, false
		}
		args = obj
	}
	if strings.HasSuffix(path, liveSuffix) {
		if v, set := args["dry_run"]; set && v != false {
			return nil, false
		}
		args["dry_run"] = false
	}
	out, err := json.Marshal(args)

	return out, err == nil
}

func (g actGate) humanHandle(azp string) (string, bool) {
	handle, ok := strings.CutPrefix(azp, spiffeScheme+g.trustDomain+"/human/")
	if !ok || g.trustDomain == "" || !notes.HandleRE.MatchString(handle) {
		return "", false
	}

	return handle, true
}

// wrap is the handler the REST door runs every request through.
func (g actGate) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		client := caller.From(req)
		if client.Assertion.Present() {
			g.asserted(writer, req, client, next)

			return
		}
		if !isWrite(req) {
			next.ServeHTTP(writer, req)

			return
		}
		ctx := req.Context()
		if author, ok := g.callerAuthor(client, verbOf(req.URL.Path)); ok {
			next.ServeHTTP(writer, req.WithContext(chaosdial.WithAuthor(ctx, author)))

			return
		}
		if subject, ok := g.callerSubject(client); ok {
			next.ServeHTTP(writer, req.WithContext(chaosdial.WithCallerSubject(ctx, subject)))

			return
		}
		next.ServeHTTP(writer, req)
	})
}

func (g actGate) callerAuthor(client caller.Caller, verb string) (chaosdial.Author, bool) {
	if g.trustDomain == "" || client.Service == "" {
		return chaosdial.Author{}, false
	}
	handle, ok := strings.CutPrefix(client.Subject, spiffeScheme+g.trustDomain+"/human/")
	if !ok || !notes.HandleRE.MatchString(handle) {
		return chaosdial.Author{}, false
	}
	jti := ""
	if client.Txn != "" {
		jti = "txn:" + client.Txn
	}

	return chaosdial.Author{
		AuthoredBy: "human/" + handle,
		Subject:    client.Subject,
		Via:        client.Service,
		JTI:        jti,
		Verb:       verb,
	}, true
}

func (g actGate) callerSubject(client caller.Caller) (string, bool) {
	if g.trustDomain == "" || client.Service == "" {
		return "", false
	}
	rest, ok := strings.CutPrefix(client.Subject, spiffeScheme+g.trustDomain+"/")
	if !ok || len(client.Subject) > maxSubject || !subjectPath.MatchString(rest) {
		return "", false
	}

	return client.Subject, true
}

func (g actGate) asserted(writer http.ResponseWriter, req *http.Request, client caller.Caller, next http.Handler) {
	assertion := client.Assertion
	refused := assertionShape(req, assertion)
	if refused != nil {
		refusal(writer, refused)

		return
	}
	body, verb, refused := readAsserted(req, assertion)
	if refused != nil {
		refusal(writer, refused)

		return
	}
	handle, refused := g.claimAssertion(req, assertion)
	if refused != nil {
		refusal(writer, refused)

		return
	}
	author := chaosdial.Author{
		AuthoredBy: "human/" + handle,
		Subject:    spiffeScheme + g.trustDomain + "/human/" + handle,
		Via:        client.Service, JTI: assertion.Jti, Verb: verb,
	}
	replay := req.WithContext(chaosdial.WithAuthor(req.Context(), author))
	replay.Body = io.NopCloser(bytes.NewReader(body))
	replay.ContentLength = int64(len(body))
	next.ServeHTTP(writer, replay)
}

func assertionShape(req *http.Request, assertion caller.Assertion) *notes.ActRefusalError {
	if assertion.Act == "" || assertion.Jti == "" || assertion.ArgsSHA256 == "" || assertion.Azp == "" {
		return invalid("malformed")
	}
	if !isWrite(req) {
		return &notes.ActRefusalError{
			Status: http.StatusForbidden,
			Code:   notes.CodeActForbidden,
			Detail: "an act assertion rides only the note write verbs",
		}
	}

	return nil
}

func readAsserted(req *http.Request, assertion caller.Assertion) ([]byte, string, *notes.ActRefusalError) {
	body, err := io.ReadAll(io.LimitReader(req.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return nil, "", &notes.ActRefusalError{
			Status: http.StatusRequestEntityTooLarge, Code: notes.CodeActInvalid, Detail: "unreadable body",
		}
	}
	verb := verbOf(req.URL.Path)
	tool := toolPrefix + verb
	if assertion.Act != tool {
		return nil, "", &notes.ActRefusalError{
			Status: http.StatusForbidden,
			Code:   notes.CodeActForbidden,
			Detail: "the assertion names another act",
		}
	}
	args, found := assembled(req.URL.Path, body)
	if !found {
		return nil, "", invalid("malformed")
	}
	err = assertion.Check(tool, args)
	if err != nil {
		return nil, "", invalid("args do not match the assertion")
	}

	return body, verb, nil
}

func (g actGate) claimAssertion(req *http.Request, assertion caller.Assertion) (string, *notes.ActRefusalError) {
	handle, found := g.humanHandle(assertion.Azp)
	if !found {
		return "", invalid("azp is not a human of this trust domain")
	}
	fresh, err := g.jti.ClaimJti(req.Context(), assertion.Jti, time.Now().Add(spentJtiTTL).Unix())
	if err != nil {
		return "", &notes.ActRefusalError{
			Status: http.StatusServiceUnavailable,
			Code:   notes.CodeActUnavailable,
			Detail: "single use could not be recorded",
		}
	}
	if !fresh {
		return "", &notes.ActRefusalError{
			Status: http.StatusUnauthorized, Code: notes.CodeActReplayed, Detail: "already used",
		}
	}

	return handle, nil
}
