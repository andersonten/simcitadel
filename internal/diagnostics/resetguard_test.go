package diagnostics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andersonten/simcitadel/internal/config"
)

// markerManagementAPI answers 200 for the marker exchange paths it holds and
// 404 for every other path.
func markerManagementAPI(t *testing.T, present ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, path := range present {
			if r.URL.EscapedPath() == path {
				_, _ = w.Write([]byte(`{}`))
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestCheckResetGuard_ReportsTheVerdictTheMarkersAndTheTargets holds the reset
// guard row of SDD section 12.3. The check fails on each rule that run and
// reset enforce, and its message lists the markers it found and the targets
// that the reset touches.
func TestCheckResetGuard_ReportsTheVerdictTheMarkersAndTheTargets(t *testing.T) {
	srv := markerManagementAPI(t,
		"/api/exchanges/%2F/citadel.environment.local",
		"/api/exchanges/team-a/ta.environment.pr-1",
		"/api/exchanges/%2F/citadel.environment.eu-live",
	)

	cases := []struct {
		name       string
		env        config.EnvironmentConfig
		amqpPath   string
		wantStatus string
		wantIn     []string
		wantFix    string
	}{
		{
			name:       "a fully marked environment",
			env:        config.EnvironmentConfig{Name: "local", AllowReset: true},
			amqpPath:   "/",
			wantStatus: statusPass,
			wantIn: []string{
				"environment.allowReset is true",
				`The name "local" passes the denylist`,
				"Found the rabbitmq marker exchange citadel.environment.local in vhost /",
				"The reset touches",
				"rabbitmq queues of vhost /",
			},
		},
		{
			name:       "a prefixed environment in a named vhost",
			env:        config.EnvironmentConfig{Name: "pr-1", NamePrefix: "ta.", AllowReset: true},
			amqpPath:   "/team-a",
			wantStatus: statusPass,
			wantIn:     []string{"Found the rabbitmq marker exchange ta.environment.pr-1 in vhost team-a"},
		},
		{
			name:       "no opt-in",
			env:        config.EnvironmentConfig{Name: "local"},
			amqpPath:   "/",
			wantStatus: statusFail,
			wantIn:     []string{"environment.allowReset is not true"},
			wantFix:    "environment.allowReset: true",
		},
		{
			name:       "a denied name",
			env:        config.EnvironmentConfig{Name: "eu-live", AllowReset: true},
			amqpPath:   "/",
			wantStatus: statusFail,
			wantIn:     []string{`denied token "live"`},
			wantFix:    "--i-know-this-is-not-prod",
		},
		{
			name:       "an absent broker marker",
			env:        config.EnvironmentConfig{Name: "staging", AllowReset: true},
			amqpPath:   "/",
			wantStatus: statusFail,
			wantIn:     []string{"The rabbitmq marker exchange citadel.environment.staging is absent in vhost /"},
			wantFix:    "PUT /api/exchanges/%2F/citadel.environment.staging",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.CitadelConfig{
				Environment: tc.env,
				Targets: config.TargetsConfig{
					WireMock: &config.WireMockTarget{URL: srv.URL, AdminURL: srv.URL + "/__admin"},
					RabbitMQ: &config.RabbitMQTarget{
						AMQPURL:       "amqp://citadel:citadel-secret@127.0.0.1:5672" + tc.amqpPath,
						ManagementURL: srv.URL,
					},
				},
			}

			got := checkResetGuard(context.Background(), cfg)
			if got.Name != "reset-guard" {
				t.Errorf("name = %q, want reset-guard", got.Name)
			}
			if got.Status != tc.wantStatus {
				t.Fatalf("status = %q, want %q. Message: %q", got.Status, tc.wantStatus, got.Message)
			}
			for _, want := range tc.wantIn {
				if !strings.Contains(got.Message, want) {
					t.Errorf("message %q does not contain %q", got.Message, want)
				}
			}
			if !strings.Contains(got.Remediation, tc.wantFix) {
				t.Errorf("remediation %q does not contain %q", got.Remediation, tc.wantFix)
			}
		})
	}
}

// TestCheckResetGuard_UnreadableAppDB_DoesNotFailTheCheck keeps the app-db
// marker informational. Only a scenario with reset.truncate needs it, and
// doctor does not read the scenarios.
func TestCheckResetGuard_UnreadableAppDB_DoesNotFailTheCheck(t *testing.T) {
	srv := markerManagementAPI(t, "/api/exchanges/%2F/citadel.environment.local")
	cfg := &config.CitadelConfig{
		Environment: config.EnvironmentConfig{Name: "local", AllowReset: true},
		Targets: config.TargetsConfig{
			RabbitMQ: &config.RabbitMQTarget{AMQPURL: "amqp://u:p@127.0.0.1:5672/", ManagementURL: srv.URL},
			AppDB:    &config.DatabaseTarget{Driver: "mysql", DSN: "mysql://nowhere"},
		},
	}

	got := checkResetGuard(context.Background(), cfg)
	if got.Status != statusPass {
		t.Fatalf("status = %q, want pass. Message: %q", got.Status, got.Message)
	}
	for _, want := range []string{"app-db marker", "reset.truncate", "CREATE TABLE citadel_environment", "app-db tables of reset.truncate"} {
		if !strings.Contains(got.Message, want) {
			t.Errorf("message %q does not contain %q", got.Message, want)
		}
	}
}
