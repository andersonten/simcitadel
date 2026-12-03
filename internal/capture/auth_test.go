package capture

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandler_TokenSet_ProtectsEveryRouteExceptHealth(t *testing.T) {
	routes := []struct {
		method string
		path   string
		open   int
	}{
		{method: http.MethodGet, path: "/captured", open: http.StatusOK},
		{method: http.MethodGet, path: "/captured/count", open: http.StatusOK},
		{method: http.MethodDelete, path: "/captured", open: http.StatusNoContent},
		{method: http.MethodGet, path: "/health", open: http.StatusOK},
	}
	headers := []struct {
		name          string
		authorization string
		protected     bool
	}{
		{name: "no header", protected: true},
		{name: "wrong token", authorization: "Bearer wrong", protected: true},
		{name: "right token", authorization: "Bearer s3cret"},
	}

	for _, route := range routes {
		for _, header := range headers {
			t.Run(route.method+" "+route.path+" with "+header.name, func(t *testing.T) {
				srv := testServer(NewBuffer(10), map[string]string{"x": "bound"})
				srv.SetToken("s3cret")

				req := httptest.NewRequest(route.method, route.path, nil)
				if header.authorization != "" {
					req.Header.Set("Authorization", header.authorization)
				}
				rec := httptest.NewRecorder()
				srv.Handler().ServeHTTP(rec, req)

				want := route.open
				if header.protected && route.path != "/health" {
					want = http.StatusUnauthorized
				}
				if rec.Code != want {
					t.Errorf("status = %d, want %d", rec.Code, want)
				}
			})
		}
	}
}

func TestHandler_NoToken_KeepsEveryRouteOpen(t *testing.T) {
	srv := testServer(NewBuffer(10), map[string]string{"x": "bound"})

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/captured", nil))

	if rec.Code != http.StatusNoContent {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusNoContent)
	}
}
