package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// refuseNonObjectBody refuses a body that is valid JSON and not an object with
// the sentence the fleet's callers read; a body that is not JSON at all is the
// adapter's to refuse.
func refuseNonObjectBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		if !carriesObjectBody(req) {
			next.ServeHTTP(writer, req)

			return
		}
		body, err := io.ReadAll(io.LimitReader(req.Body, maxBody+1))
		req.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), req.Body))
		if err != nil || len(body) > maxBody {
			next.ServeHTTP(writer, req)

			return
		}
		if validNonObject(body) {
			writer.Header().Set("Content-Type", "application/json")
			writer.Header().Set("X-Star", Star)
			writer.WriteHeader(http.StatusBadRequest)
			_, _ = writer.Write([]byte(`{"code":"bad_args","detail":"the body is not a JSON object"}`))

			return
		}
		next.ServeHTTP(writer, req)
	})
}

func carriesObjectBody(req *http.Request) bool {
	return req.Body != nil && (req.Method == http.MethodPost || req.Method == http.MethodDelete) &&
		strings.HasPrefix(req.URL.Path, "/v1/")
}

func validNonObject(body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	var obj map[string]json.RawMessage

	return len(trimmed) > 0 && json.Valid(trimmed) && (json.Unmarshal(trimmed, &obj) != nil || obj == nil)
}
