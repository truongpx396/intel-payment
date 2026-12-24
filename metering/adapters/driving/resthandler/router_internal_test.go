package resthandler

import (
	"net/http"
	"net/http/httptest"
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
