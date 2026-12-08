package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"git.notusmi.com/rob/stellar-core-go/restwire"
)

func get(t *testing.T, req *http.Request) (int, []byte) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode, raw
}

// TestRestwireRoutesFileRevisionsByRepoToAServedForm hands restwire the
// document the door serves and the call the hades gateway makes, and sends the
// route restwire picks: it answers what the path form answers.
func TestRestwireRoutesFileRevisionsByRepoToAServedForm(t *testing.T) {
	var seeded tapeCase
	for _, file := range loadTapes(t) {
		for _, c := range file.Cases {
			if c.ID == "revisions.json: file_revisions/reads" {
				seeded = c
			}
		}
	}
	if seeded.ID == "" {
		t.Fatal("the file_revisions/reads case is not on the tape")
	}
	running := startDoor(t, seeded, &logBuffer{})
	ctx := context.Background()

	docReq, err := http.NewRequestWithContext(ctx, http.MethodGet, running.base+"/openapi.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	status, raw := get(t, docReq)
	if status != http.StatusOK {
		t.Fatalf("/openapi.json answered %d", status)
	}
	doc, err := restwire.ParseDoc(raw)
	if err != nil {
		t.Fatal(err)
	}
	call, err := doc.Decompose("file_revisions", restwire.Args{"repo": json.RawMessage(`"vault"`)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(call.RawQuery, "repo=vault") {
		t.Fatalf(
			"restwire chose %s %s?%s, want the query form the document advertises",
			call.Method,
			call.Path,
			call.RawQuery,
		)
	}
	chosen, err := call.HTTP(ctx, running.base)
	if err != nil {
		t.Fatal(err)
	}
	gotStatus, gotBody := get(t, chosen)
	if gotStatus != http.StatusOK {
		t.Fatalf("%s answered %d: %s", chosen.URL, gotStatus, gotBody)
	}
	pathForm, err := http.NewRequestWithContext(ctx, http.MethodGet, running.base+"/v1/file_revisions/repo/vault", nil)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus, wantBody := get(t, pathForm)
	if wantStatus != http.StatusOK || !bytes.Equal(gotBody, wantBody) {
		t.Errorf("query form answered %s, path form %d %s", gotBody, wantStatus, wantBody)
	}
}
