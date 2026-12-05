package server

import (
	"github.com/open-free-llm-api/lapwing/internal/config"
	"net/http/httptest"
	"testing"
)

func TestRequestIDOnUnauthorized(t *testing.T) {
	s := NewServer(&config.Config{APIKey: "secret"}, nil, nil, nil, nil, "")
	w := httptest.NewRecorder()
	s.Routes().ServeHTTP(w, httptest.NewRequest("POST", "/v1/responses", nil))
	if w.Code != 401 || w.Header().Get("X-Request-ID") == "" {
		t.Fatalf("status=%d headers=%v", w.Code, w.Header())
	}
}
