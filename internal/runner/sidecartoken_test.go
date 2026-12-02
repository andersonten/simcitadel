package runner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/andersonten/simcitadel/internal/bearer"
	"github.com/andersonten/simcitadel/internal/config"
)

// guardedSidecar answers the reset, the conformance and the bundle calls of
// the runner behind the given bearer token.
func guardedSidecar(t *testing.T, token string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /captured", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /captured", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"exchange":"x","routingKey":"k"}]`))
	})
	mux.HandleFunc("POST /budget/reset", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(bearer.Require(token, mux))
	t.Cleanup(srv.Close)
	return srv
}

func sidecarTokenConfig(triggerURL, captureURL, triggerToken, captureToken string) *config.CitadelConfig {
	return &config.CitadelConfig{
		Version:     1,
		Environment: config.EnvironmentConfig{Name: "verify", AllowReset: true},
		Targets: config.TargetsConfig{
			EventTrigger: &config.EventTriggerTarget{URL: triggerURL, Token: triggerToken},
			EventCapture: &config.EventCaptureTarget{URL: captureURL, Token: captureToken},
		},
	}
}

func TestReset_SidecarTokens_ClearTheCaptureAndTheBudget(t *testing.T) {
	trigger := guardedSidecar(t, "trigger-token")
	capture := guardedSidecar(t, "capture-token")

	cases := []struct {
		name                       string
		triggerToken, captureToken string
		wantErr                    bool
	}{
		{"the right tokens", "trigger-token", "capture-token", false},
		{"no capture token", "trigger-token", "", true},
		{"no trigger token", "", "capture-token", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := sidecarTokenConfig(trigger.URL, capture.URL, tc.triggerToken, tc.captureToken)
			err := Reset(context.Background(), cfg, "run-1", http.DefaultClient, nil)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Reset error = %v, want error %v", err, tc.wantErr)
			}
		})
	}
}

func TestCheckConformance_CaptureToken_ReadsTheCapturedMessages(t *testing.T) {
	capture := guardedSidecar(t, "capture-token")

	cfg := sidecarTokenConfig("", capture.URL, "", "capture-token")
	cfg.Capture.Ignore = []string{"x"}
	if err := CheckConformance(context.Background(), cfg, http.DefaultClient); err != nil {
		t.Fatalf("CheckConformance with the right token: %v", err)
	}

	cfg.Targets.EventCapture.Token = ""
	if err := CheckConformance(context.Background(), cfg, http.DefaultClient); err == nil {
		t.Fatal("CheckConformance without the token passed, want the 401 as an error")
	}
}

func TestCollectBundleData_CaptureToken_ReadsTheCapturedMessages(t *testing.T) {
	capture := guardedSidecar(t, "capture-token")
	cfg := sidecarTokenConfig("", capture.URL, "", "capture-token")

	bc := collectBundleData(context.Background(), RunConfig{Config: cfg, BundleDir: t.TempDir()}, "run-1", nil, nil)
	if len(bc.Captured) != 1 {
		t.Fatalf("bundle captured = %v, want the one message behind the token", bc.Captured)
	}
}
