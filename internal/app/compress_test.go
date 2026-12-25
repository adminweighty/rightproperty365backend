package app

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// API 0.83.0: a text answer is compressed for a client that asks, and for
// nobody else.
func TestResponsesAreCompressedOnRequest(t *testing.T) {
	e := newEnv(t)

	ask := func(encoding string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v1/i18n/languages", nil)
		if encoding != "" {
			req.Header.Set("Accept-Encoding", encoding)
		}
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
		return rec
	}

	plain := ask("")
	wantStatus(t, plain, http.StatusOK)
	if got := plain.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("no Accept-Encoding: Content-Encoding = %q, want none", got)
	}

	zipped := ask("gzip")
	wantStatus(t, zipped, http.StatusOK)
	if got := zipped.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if got := zipped.Header().Values("Vary"); !slices.Contains(got, "Accept-Encoding") {
		t.Fatalf("Vary = %v, want Accept-Encoding among them", got)
	}
	zr, err := gzip.NewReader(zipped.Body)
	if err != nil {
		t.Fatalf("body is not gzip: %v", err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != plain.Body.String() {
		t.Fatalf("unzipped body differs from the plain one:\n%s\n%s", raw, plain.Body)
	}
	var body struct {
		Default string `json:"default"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Default == "" {
		t.Fatalf("unzipped body is not the languages answer: %v %s", err, raw)
	}

	// The validators survive: a client that sends back the ETag gets 304.
	if etag := zipped.Header().Get("ETag"); etag != "" {
		req := httptest.NewRequest(http.MethodGet, "/v1/i18n/languages", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		req.Header.Set("If-None-Match", etag)
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
		wantStatus(t, rec, http.StatusNotModified)
	} else {
		t.Fatal("the cacheable answer lost its ETag")
	}
}
