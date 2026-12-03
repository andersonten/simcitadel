package trigger_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	citadelamqp "github.com/andersonten/simcitadel/internal/amqp"
	"github.com/andersonten/simcitadel/internal/trigger"
)

func TestHandler_TokenSet_ProtectsEveryRouteExceptHealth(t *testing.T) {
	routes := []struct {
		method string
		path   string
		body   string
		open   int
	}{
		{method: http.MethodPost, path: "/publish", body: validEvent(), open: http.StatusAccepted},
		{method: http.MethodPost, path: "/publish-sequence", body: "[" + validEvent() + "]", open: http.StatusAccepted},
		{method: http.MethodPost, path: "/budget/reset", body: `{"runId":"r"}`, open: http.StatusOK},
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
			t.Run(route.path+" with "+header.name, func(t *testing.T) {
				srv := trigger.NewServer(&mockPublisher{result: &citadelamqp.PublishResult{}}, trigger.NewBudget(100), func() bool { return true })
				srv.SetToken("s3cret")

				req := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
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
	srv := trigger.NewServer(&mockPublisher{result: &citadelamqp.PublishResult{}}, trigger.NewBudget(100), func() bool { return true })

	req := httptest.NewRequest(http.MethodPost, "/publish", strings.NewReader(validEvent()))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusAccepted)
	}
}
