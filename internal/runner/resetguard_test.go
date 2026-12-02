package runner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andersonten/simcitadel/internal/config"
)

// TestCheckResetPolicy_OptInAndDenylist_ExitInvalidInput holds the first two
// rules of the reset guard of SDD section 4.9. The override flag lifts the
// denylist and never the opt-in.
func TestCheckResetPolicy_OptInAndDenylist_ExitInvalidInput(t *testing.T) {
	cases := []struct {
		name     string
		env      config.EnvironmentConfig
		override bool
		wantIn   []string
	}{
		{
			name: "a marked test environment",
			env:  config.EnvironmentConfig{Name: "local", AllowReset: true},
		},
		{
			name:   "no opt-in",
			env:    config.EnvironmentConfig{Name: "local"},
			wantIn: []string{"environment.allowReset", `"local"`},
		},
		{
			name:     "no opt-in with the override",
			env:      config.EnvironmentConfig{Name: "local"},
			override: true,
			wantIn:   []string{"environment.allowReset"},
		},
		{
			name:   "a denied name",
			env:    config.EnvironmentConfig{Name: "team-prod", AllowReset: true},
			wantIn: []string{`"team-prod"`, `"prod"`, "--i-know-this-is-not-prod"},
		},
		{
			name:     "a denied name with the override",
			env:      config.EnvironmentConfig{Name: "team-prod", AllowReset: true},
			override: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckResetPolicy(tc.env, tc.override)
			if len(tc.wantIn) == 0 {
				if err != nil {
					t.Fatalf("CheckResetPolicy = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatal("CheckResetPolicy = nil, want an error")
			}
			if got := ClassifyError(err); got != ExitInvalidInput {
				t.Errorf("ClassifyError = %d, want %d", got, ExitInvalidInput)
			}
			for _, want := range tc.wantIn {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not name %s", err.Error(), want)
				}
			}
		})
	}
}

// markerBroker answers the exchange read of the broker marker with one status
// and records the escaped path it was asked for.
func markerBroker(t *testing.T, status int) (*httptest.Server, *string) {
	t.Helper()
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.EscapedPath()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &asked
}

// TestCheckEnvironmentMarkers_BrokerMarker_NamesTheTargetOnFailure holds the
// broker marker of SDD section 4.9. A 404 is an absent marker and exits 2, and
// the message names the target, the exchange and the vhost.
func TestCheckEnvironmentMarkers_BrokerMarker_NamesTheTargetOnFailure(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		amqpPath   string
		namePrefix string
		wantPath   string
		wantCode   int
		wantMsg    string
	}{
		{
			name:     "the marker exists",
			status:   http.StatusOK,
			amqpPath: "/",
			wantPath: "/api/exchanges/%2F/citadel.environment.local",
			wantCode: ExitSuccess,
		},
		{
			name:     "the marker is absent",
			status:   http.StatusNotFound,
			amqpPath: "/",
			wantPath: "/api/exchanges/%2F/citadel.environment.local",
			wantCode: ExitInvalidInput,
			wantMsg:  "rabbitmq: exchange citadel.environment.local is absent in vhost /",
		},
		{
			name:       "the marker of a prefixed environment in a named vhost",
			status:     http.StatusNotFound,
			amqpPath:   "/team%2Fa",
			namePrefix: "ta.",
			wantPath:   "/api/exchanges/team%2Fa/ta.environment.local",
			wantCode:   ExitInvalidInput,
			wantMsg:    "rabbitmq: exchange ta.environment.local is absent in vhost team/a",
		},
		{
			name:     "the broker answers an error",
			status:   http.StatusInternalServerError,
			amqpPath: "/",
			wantPath: "/api/exchanges/%2F/citadel.environment.local",
			wantCode: ExitEnvironment,
			wantMsg:  "rabbitmq:",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, asked := markerBroker(t, tc.status)
			cfg := &config.CitadelConfig{
				Environment: config.EnvironmentConfig{Name: "local", NamePrefix: tc.namePrefix, AllowReset: true},
				Targets: config.TargetsConfig{RabbitMQ: &config.RabbitMQTarget{
					AMQPURL:       "amqp://u:p@broker:5672" + tc.amqpPath,
					ManagementURL: srv.URL,
				}},
			}

			err := CheckEnvironmentMarkers(context.Background(), cfg, srv.Client(), nil, false)
			if *asked != tc.wantPath {
				t.Errorf("the check read %q, want %q", *asked, tc.wantPath)
			}
			got := ExitSuccess
			if err != nil {
				got = ClassifyError(err)
			}
			if got != tc.wantCode {
				t.Fatalf("CheckEnvironmentMarkers = %v (exit %d), want exit %d", err, got, tc.wantCode)
			}
			if tc.wantMsg != "" && !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantMsg)
			}
		})
	}
}

// TestCheckEnvironmentMarkers_TruncateWithoutAppDB_LeavesTheErrorToTheReset
// keeps the database marker to a connected database. A truncate without an
// app-db target already fails the reset at exit 3 before any table changes.
func TestCheckEnvironmentMarkers_TruncateWithoutAppDB_LeavesTheErrorToTheReset(t *testing.T) {
	srv, _ := markerBroker(t, http.StatusOK)
	cfg := &config.CitadelConfig{
		Environment: config.EnvironmentConfig{Name: "local", AllowReset: true},
		Targets: config.TargetsConfig{RabbitMQ: &config.RabbitMQTarget{
			AMQPURL: "amqp://u:p@broker:5672/", ManagementURL: srv.URL,
		}},
	}
	if err := CheckEnvironmentMarkers(context.Background(), cfg, srv.Client(), nil, true); err != nil {
		t.Errorf("CheckEnvironmentMarkers = %v, want nil", err)
	}
}

// TestRun_ResetGuard_StopsBeforeTheLockOrBeforeTheWireMockLoad holds the place
// of the reset guard in the phase table of SDD section 4.2. The opt-in and the
// denylist need no target, so they stop the run before the lock. The broker
// marker needs the broker, so it runs after the preflight and before phase 5.
// No case reaches a reset.
func TestRun_ResetGuard_StopsBeforeTheLockOrBeforeTheWireMockLoad(t *testing.T) {
	cases := []struct {
		name         string
		mutate       func(*config.CitadelConfig)
		override     bool
		markerStatus int
		wantCode     int
		wantLock     bool
		wantLog      string
	}{
		{
			name:     "no opt-in",
			mutate:   func(c *config.CitadelConfig) { c.Environment.AllowReset = false },
			wantCode: ExitInvalidInput,
			wantLog:  "environment.allowReset",
		},
		{
			name:     "a denied name",
			mutate:   func(c *config.CitadelConfig) { c.Environment.Name = "eu-live" },
			wantCode: ExitInvalidInput,
			wantLog:  "--i-know-this-is-not-prod",
		},
		{
			name:         "an absent broker marker",
			markerStatus: http.StatusNotFound,
			wantCode:     ExitInvalidInput,
			wantLock:     true,
			wantLog:      "rabbitmq: exchange citadel.environment.verify is absent in vhost /",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var locked bool
			orig := acquireLock
			acquireLock = func(ctx context.Context, amqpURL, namePrefix, environment string) (*Lock, error) {
				locked = true
				return &Lock{}, nil
			}
			t.Cleanup(func() { acquireLock = orig })
			logs := captureLogs(t)

			env := newLifecycleEnv(t)
			if tc.markerStatus != 0 {
				env.markerStatus.Store(int64(tc.markerStatus))
			}
			cfg := env.config()
			if tc.mutate != nil {
				tc.mutate(cfg)
			}
			path := writeScenario(t, t.TempDir(), "a.yaml", scenarioAllPass)

			code, events := runCapture(t, RunConfig{ScenarioPaths: []string{path}, Config: cfg, OverrideDenylist: tc.override})
			if code != tc.wantCode {
				t.Fatalf("exit = %d, want %d\n%s", code, tc.wantCode, dumpEvents(events))
			}
			if locked != tc.wantLock {
				t.Errorf("lock taken = %v, want %v", locked, tc.wantLock)
			}
			if got := env.scenarioResets.Load(); got != 0 {
				t.Errorf("the WireMock reset ran %d time(s), want 0", got)
			}
			if !strings.Contains(logs.String(), tc.wantLog) {
				t.Errorf("the logs do not name %q:\n%s", tc.wantLog, logs.String())
			}
		})
	}
}

// TestRun_DeniedNameWithTheOverride_Runs holds the override flag of SDD
// section 4.9: it lifts the denylist for a name that misleads.
func TestRun_DeniedNameWithTheOverride_Runs(t *testing.T) {
	stubLock(t)
	env := newLifecycleEnv(t)
	cfg := env.config()
	cfg.Environment.Name = "live-demo"
	path := writeScenario(t, t.TempDir(), "a.yaml", scenarioAllPass)

	code, events := runCapture(t, RunConfig{ScenarioPaths: []string{path}, Config: cfg, OverrideDenylist: true})
	if code != ExitSuccess {
		t.Fatalf("exit = %d, want %d\n%s", code, ExitSuccess, dumpEvents(events))
	}
	if env.scenarioResets.Load() != 1 {
		t.Errorf("the WireMock reset ran %d time(s), want 1", env.scenarioResets.Load())
	}
}
