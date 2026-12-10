package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRemovedUpdateRoutesReturnNotFound(t *testing.T) {
	s := &Server{jwtKey: []byte(strings.Repeat("k", 32))}
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/update/check"},
		{http.MethodPost, "/api/update/apply"},
		{http.MethodPost, "/api/update/rollback"},
		{http.MethodGet, "/api/update/stream"},
	} {
		t.Run(route.path, func(t *testing.T) {
			req := httptest.NewRequest(route.method, route.path, nil)
			req.Header.Set("Authorization", "Bearer "+token)
			response := httptest.NewRecorder()
			h.ServeHTTP(response, req)
			if response.Code != http.StatusNotFound {
				t.Fatalf("제거한 경로 %s %s: status=%d, want 404", route.method, route.path, response.Code)
			}
		})
	}
}
