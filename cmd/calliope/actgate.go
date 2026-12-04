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

func refusal(w http.ResponseWriter, e *notes.ActRefusal) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Star", Star)
	w.WriteHeader(e.Status)
	body, _ := json.Marshal(map[string]string{"code": e.Code, "detail": e.Detail})
	_, _ = w.Write(body)
}

func invalid(detail string) *notes.ActRefusal {
	return &notes.ActRefusal{Status: http.StatusUnauthorized, Code: notes.CodeActInvalid, Detail: detail}
}

// verbOf is write_container of /v1/write_container, delete_note of
// /v1/delete_note/live.
func verbOf(path string) string {
	rest := strings.TrimPrefix(path, verbPathPrefix)
	verb, _, _ := strings.Cut(rest, "/")
	return verb
}

func isWrite(r *http.Request) bool {
	return (r.Method == http.MethodPost || r.Method == http.MethodDelete) && notes.WriteVerbPaths.Has(r.URL.Path)
}

// assembled is the arguments the adapter will assemble for path from body: the
// /live path injects dry_run:false, and a body that contradicts it is refused.
func assembled(path string, body []byte) (json.RawMessage, bool) {
	args := map[string]any{}
	if len(bytes.TrimSpace(body)) != 0 {
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		var parsed any
		if err := dec.Decode(&parsed); err != nil || dec.More() {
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
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := caller.From(r)
		if c.Assertion.Present() {
			g.asserted(w, r, c, next)
			return
		}
		if !isWrite(r) {
			next.ServeHTTP(w, r)
			return
		}
		ctx := r.Context()
		if author, ok := g.callerAuthor(c, verbOf(r.URL.Path)); ok {
			next.ServeHTTP(w, r.WithContext(chaosdial.WithAuthor(ctx, author)))
			return
		}
		if subject, ok := g.callerSubject(c); ok {
			next.ServeHTTP(w, r.WithContext(chaosdial.WithCallerSubject(ctx, subject)))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (g actGate) callerAuthor(c caller.Caller, verb string) (chaosdial.Author, bool) {
	if g.trustDomain == "" || c.Service == "" {
		return chaosdial.Author{}, false
	}
	handle, ok := strings.CutPrefix(c.Subject, spiffeScheme+g.trustDomain+"/human/")
	if !ok || !notes.HandleRE.MatchString(handle) {
		return chaosdial.Author{}, false
	}
	jti := ""
	if c.Txn != "" {
		jti = "txn:" + c.Txn
	}
	return chaosdial.Author{AuthoredBy: "human/" + handle, Subject: c.Subject, Via: c.Service, JTI: jti, Verb: verb}, true
}

func (g actGate) callerSubject(c caller.Caller) (string, bool) {
	if g.trustDomain == "" || c.Service == "" {
		return "", false
	}
	rest, ok := strings.CutPrefix(c.Subject, spiffeScheme+g.trustDomain+"/")
	if !ok || len(c.Subject) > maxSubject || !subjectPath.MatchString(rest) {
		return "", false
	}
	return c.Subject, true
}

func (g actGate) asserted(w http.ResponseWriter, r *http.Request, c caller.Caller, next http.Handler) {
	a := c.Assertion
	if a.Act == "" || a.Jti == "" || a.ArgsSHA256 == "" || a.Azp == "" {
		refusal(w, invalid("malformed"))
		return
	}
	if !isWrite(r) {
		refusal(w, &notes.ActRefusal{Status: http.StatusForbidden, Code: notes.CodeActForbidden, Detail: "an act assertion rides only the note write verbs"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		refusal(w, &notes.ActRefusal{Status: http.StatusRequestEntityTooLarge, Code: notes.CodeActInvalid, Detail: "unreadable body"})
		return
	}
	verb := verbOf(r.URL.Path)
	tool := toolPrefix + verb
	if a.Act != tool {
		refusal(w, &notes.ActRefusal{Status: http.StatusForbidden, Code: notes.CodeActForbidden, Detail: "the assertion names another act"})
		return
	}
	args, ok := assembled(r.URL.Path, body)
	if !ok {
		refusal(w, invalid("malformed"))
		return
	}
	if err := a.Check(tool, args); err != nil {
		refusal(w, invalid("args do not match the assertion"))
		return
	}
	handle, ok := g.humanHandle(a.Azp)
	if !ok {
		refusal(w, invalid("azp is not a human of this trust domain"))
		return
	}
	fresh, err := g.jti.ClaimJti(r.Context(), a.Jti, time.Now().Add(spentJtiTTL).Unix())
	if err != nil {
		refusal(w, &notes.ActRefusal{Status: http.StatusServiceUnavailable, Code: notes.CodeActUnavailable, Detail: "single use could not be recorded"})
		return
	}
	if !fresh {
		refusal(w, &notes.ActRefusal{Status: http.StatusUnauthorized, Code: notes.CodeActReplayed, Detail: "already used"})
		return
	}
	author := chaosdial.Author{
		AuthoredBy: "human/" + handle,
		Subject:    spiffeScheme + g.trustDomain + "/human/" + handle,
		Via:        c.Service, JTI: a.Jti, Verb: verb,
	}
	replay := r.WithContext(chaosdial.WithAuthor(r.Context(), author))
	replay.Body = io.NopCloser(bytes.NewReader(body))
	replay.ContentLength = int64(len(body))
	next.ServeHTTP(w, replay)
}
