package resthandler

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Admit and Record pass the router on every request. A route that is not the one asked for must cost it nothing, so
// that what a request allocates does not grow with the number of routes the service has.
//
//nolint:paralleltest // testing.AllocsPerRun refuses to run in a parallel test
func TestARouteThatDoesNotMatchCostsNoAllocation(t *testing.T) {
	allocs := func(others int) float64 {
		rt := &router{}
		h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
		for i := range others {
			rt.add(Route{Method: http.MethodPost, Path: "/v1/other" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + "/{id}"}, h)
		}
		rt.add(Route{Method: http.MethodPost, Path: "/v1/usage/{key}"}, h)
		req := httptest.NewRequest(http.MethodPost, "/v1/usage/k-1", nil)
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, req) // the request's own map of path values is made once
		return testing.AllocsPerRun(200, func() { rt.ServeHTTP(w, req) })
	}
	alone, crowded := allocs(0), allocs(40)
	if crowded != alone {
		t.Fatalf("a request allocates %.0f times with 40 other routes and %.0f without them", crowded, alone)
	}
}

func BenchmarkRouter(b *testing.B) {
	rt := &router{}
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for i := range 40 {
		rt.add(Route{Method: http.MethodPost, Path: "/v1/other" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + "/{id}"}, h)
	}
	rt.add(Route{Method: http.MethodPost, Path: "/v1/usage/{key}"}, h)
	req := httptest.NewRequest(http.MethodPost, "/v1/usage/k-1", nil)
	w := httptest.NewRecorder()
	b.ReportAllocs()
	for b.Loop() {
		rt.ServeHTTP(w, req)
	}
}

// guarded is one route behind the guard, its log kept.
func guarded(h http.HandlerFunc) (http.Handler, *bytes.Buffer) {
	var log bytes.Buffer
	rt := &router{log: slog.New(slog.NewTextHandler(&log, nil))}
	rt.add(Route{Method: http.MethodGet, Path: "/x"}, h)
	return rt.guard(1<<10, 0), &log
}

// serve runs one request and returns what was written and what, if anything, was panicked out to the server.
func serve(h http.Handler) (w *httptest.ResponseRecorder, out any) {
	w = httptest.NewRecorder()
	defer func() { out = recover() }()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	return w, nil
}

// http.ErrAbortHandler is how a handler asks the server to drop the connection. It is not a failure of the request,
// and answering it with a 500 would turn an abort into a response.
func TestAnAbortedHandlerIsLeftToTheServer(t *testing.T) {
	t.Parallel()
	h, log := guarded(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	w, out := serve(h)
	if err, _ := out.(error); !errors.Is(err, http.ErrAbortHandler) {
		t.Fatalf("panicked %v out to the server, want http.ErrAbortHandler", out)
	}
	if w.Body.Len() != 0 || log.Len() != 0 {
		t.Fatalf("answered %q and logged %q for an abort", w.Body, log)
	}
}

// Once a response has begun there is no 500 to send: an error object written after it is a corrupt 200. The connection is
// dropped, so the caller sees a response that was cut short, and the panic is logged.
func TestAPanicAfterTheResponseBeganAbortsItRatherThanAppendingAnError(t *testing.T) {
	t.Parallel()
	h, log := guarded(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"half":`))
		panic("lost the other half")
	})
	w, out := serve(h)
	if w.Code != http.StatusAccepted || w.Body.String() != `{"half":` {
		t.Fatalf("answered %d %q, want only what the handler wrote", w.Code, w.Body)
	}
	if err, _ := out.(error); !errors.Is(err, http.ErrAbortHandler) {
		t.Fatalf("panicked %v out to the server, want the response aborted", out)
	}
	if !strings.Contains(log.String(), "lost the other half") {
		t.Fatalf("the panic was not logged: %q", log)
	}
}
