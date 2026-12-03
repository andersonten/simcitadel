package bearer

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
}

func TestRequire_Token_AnswersByAuthorizationHeader(t *testing.T) {
	tests := []struct {
		name   string
		token  string
		method string
		path   string
		header string
		want   int
	}{
		{name: "no token configured and no header", token: "", method: http.MethodPost, path: "/publish", want: http.StatusOK},
		{name: "no token configured and any header", token: "", method: http.MethodPost, path: "/publish", header: "Bearer other", want: http.StatusOK},
		{name: "right token", token: "s3cret", method: http.MethodPost, path: "/publish", header: "Bearer s3cret", want: http.StatusOK},
		{name: "right token with a lower case scheme", token: "s3cret", method: http.MethodGet, path: "/captured", header: "bearer s3cret", want: http.StatusOK},
		{name: "missing header", token: "s3cret", method: http.MethodPost, path: "/publish", want: http.StatusUnauthorized},
		{name: "wrong token", token: "s3cret", method: http.MethodPost, path: "/publish", header: "Bearer s3creT", want: http.StatusUnauthorized},
		{name: "longer token", token: "s3cret", method: http.MethodPost, path: "/publish", header: "Bearer s3cret2", want: http.StatusUnauthorized},
		{name: "empty token in the header", token: "s3cret", method: http.MethodPost, path: "/publish", header: "Bearer ", want: http.StatusUnauthorized},
		{name: "basic scheme", token: "s3cret", method: http.MethodDelete, path: "/captured", header: "Basic s3cret", want: http.StatusUnauthorized},
		{name: "bare token without a scheme", token: "s3cret", method: http.MethodPost, path: "/budget/reset", header: "s3cret", want: http.StatusUnauthorized},
		{name: "health stays open", token: "s3cret", method: http.MethodGet, path: "/health", want: http.StatusOK},
		{name: "a path below health is protected", token: "s3cret", method: http.MethodGet, path: "/health/x", want: http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			if tt.header != "" {
				req.Header.Set("Authorization", tt.header)
			}
			rec := httptest.NewRecorder()

			Require(tt.token, okHandler()).ServeHTTP(rec, req)

			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestRequire_Unauthorized_AnswersWithAChallengeAndNoToken(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/publish", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()

	Require("s3cret", okHandler()).ServeHTTP(rec, req)

	if got := rec.Header().Get("WWW-Authenticate"); got != `Bearer realm="citadel"` {
		t.Errorf("WWW-Authenticate = %q, want a bearer challenge", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	if body := rec.Body.String(); body != "{\"error\":\"missing or invalid bearer token\"}\n" {
		t.Errorf("body = %q", body)
	}
}

func TestSet_Token_AddsTheHeaderOnlyWhenNotEmpty(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/captured", nil)
	Set(req, "")
	if got := req.Header.Get("Authorization"); got != "" {
		t.Errorf("an empty token set Authorization = %q", got)
	}

	Set(req, "s3cret")
	if got := req.Header.Get("Authorization"); got != "Bearer s3cret" {
		t.Errorf("Authorization = %q, want Bearer s3cret", got)
	}
}
