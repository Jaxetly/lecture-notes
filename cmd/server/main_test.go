package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRoutes(t *testing.T) {
	for _, tc := range []struct {
		mode, method, path string
		status             int
		reads              int
	}{
		{"web", "GET", "/", 200, 0},
		{"web", "GET", "/healthz", 200, 1},
		{"web", "POST", "/tick", 404, 0},
		{"worker", "GET", "/healthz", 404, 0},
		{"worker", "GET", "/", 404, 0},
		{"worker", "GET", "/tick", 405, 0},
		{"worker", "POST", "/tick", 204, 1},
	} {
		t.Run(tc.mode+" "+tc.method+" "+tc.path, func(t *testing.T) {
			calls := 0
			handler := routes(tc.mode, func(context.Context) (uint64, error) { calls++; return 1, nil })
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			if w.Code != tc.status || calls != tc.reads {
				t.Fatalf("status=%d reads=%d", w.Code, calls)
			}
		})
	}
}

func TestUnavailableDatabase(t *testing.T) {
	handler := routes("web", func(context.Context) (uint64, error) { return 0, errors.New("internal details") })
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if w.Code != 503 || strings.Contains(w.Body.String(), "internal details") {
		t.Fatalf("%d: %s", w.Code, w.Body.String())
	}
}
