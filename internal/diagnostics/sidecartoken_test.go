package diagnostics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andersonten/simcitadel/internal/bearer"
	"github.com/andersonten/simcitadel/internal/config"
)

// tokenSidecar answers like the trigger and the capture service behind the
// given server token.
func tokenSidecar(t *testing.T, serverToken string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /publish", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	})
	mux.HandleFunc("GET /captured/count", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"count":0}`))
	})
	srv := httptest.NewServer(bearer.Require(serverToken, mux))
	t.Cleanup(srv.Close)
	return srv
}

func TestCheckSidecarTokens_BothSides_ReportsAMismatchOnOneSideOnly(t *testing.T) {
	cases := []struct {
		name        string
		serverToken string
		cliToken    string
		wantStatus  string
		wantText    string
	}{
		{"no token on either side", "", "", statusPass, "no token"},
		{"the same token on both sides", "s3cret", "s3cret", statusPass, "accepts"},
		{"a token on the server only", "s3cret", "", statusFail, "requires a bearer token"},
		{"a token in the CLI only", "", "s3cret", statusFail, "has no token"},
		{"two different tokens", "s3cret", "other", statusFail, "rejects"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			trigger := tokenSidecar(t, tc.serverToken)
			capture := tokenSidecar(t, tc.serverToken)
			cfg := &config.CitadelConfig{Targets: config.TargetsConfig{
				EventTrigger: &config.EventTriggerTarget{URL: trigger.URL, Token: tc.cliToken},
				EventCapture: &config.EventCaptureTarget{URL: capture.URL, Token: tc.cliToken},
			}}

			results := checkSidecarTokens(context.Background(), cfg)
			if len(results) != 2 {
				t.Fatalf("results = %v, want one per sidecar", results)
			}
			for i, want := range []string{"event-trigger-token", "event-capture-token"} {
				r := results[i]
				if r.Name != want {
					t.Errorf("result %d name = %q, want %q", i, r.Name, want)
				}
				if r.Status != tc.wantStatus || !strings.Contains(r.Message, tc.wantText) {
					t.Errorf("%s = %s %q, want %s with %q", r.Name, r.Status, r.Message, tc.wantStatus, tc.wantText)
				}
				if r.Status == statusFail && r.Remediation == "" {
					t.Errorf("%s fails with no remediation", r.Name)
				}
				for _, token := range []string{tc.serverToken, tc.cliToken} {
					if token != "" && strings.Contains(r.Message+r.Remediation, token) {
						t.Errorf("%s echoes a token: %q %q", r.Name, r.Message, r.Remediation)
					}
				}
			}
		})
	}
}

func TestCheckSidecarTokens_TargetsMissingOrDown_Skip(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()

	cases := []struct {
		name string
		cfg  *config.CitadelConfig
		want int
	}{
		{"no configuration", nil, 0},
		{"no sidecar target", &config.CitadelConfig{}, 0},
		{"unreachable sidecars", &config.CitadelConfig{Targets: config.TargetsConfig{
			EventTrigger: &config.EventTriggerTarget{URL: down.URL},
			EventCapture: &config.EventCaptureTarget{URL: down.URL},
		}}, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			results := checkSidecarTokens(context.Background(), tc.cfg)
			if len(results) != tc.want {
				t.Fatalf("results = %v, want %d", results, tc.want)
			}
			for _, r := range results {
				if r.Status != statusSkip {
					t.Errorf("%s = %s %q, want skip", r.Name, r.Status, r.Message)
				}
			}
		})
	}
}
