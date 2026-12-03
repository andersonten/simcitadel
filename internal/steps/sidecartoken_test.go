package steps

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andersonten/simcitadel/internal/bearer"
	"github.com/andersonten/simcitadel/internal/config"
	"github.com/andersonten/simcitadel/internal/scenario"
)

// These tests hold SDD section 3.3: every step that calls the event trigger or
// the event capture service sends the bearer token of that target.

const (
	testTriggerToken = "trigger-token"
	testCaptureToken = "capture-token"
)

// sidecarServer answers like the trigger and the capture service behind the
// given token, and it records the Authorization header of each request.
func sidecarServer(t *testing.T, token string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	record := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
	})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /publish", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"eventId":"e-1"}`))
	})
	mux.HandleFunc("GET /captured", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	guarded := bearer.Require(token, mux)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record.ServeHTTP(w, r)
		guarded.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

func sidecarContext(triggerURL, captureURL, appURL string) *RunContext {
	return &RunContext{
		Config: &config.CitadelConfig{
			Targets: config.TargetsConfig{
				EventTrigger: &config.EventTriggerTarget{URL: triggerURL, Token: testTriggerToken},
				EventCapture: &config.EventCaptureTarget{URL: captureURL, Token: testCaptureToken},
				App:          &config.AppTarget{URL: appURL, Auth: "default"},
			},
		},
		RunID:       "run-1",
		RunStart:    time.Now(),
		HTTPClient:  &http.Client{Timeout: 5 * time.Second},
		Variables:   map[string]any{},
		Bindings:    map[string]any{"original": map[string]any{"body": map[string]any{"a": 1}, "cloudEvents": map[string]any{"id": "e-1"}}},
		BearerToken: "app-token",
	}
}

func TestSteps_SidecarTokenSet_EveryCallSendsTheTokenOfItsTarget(t *testing.T) {
	trigger, triggerSeen := sidecarServer(t, testTriggerToken)
	capture, captureSeen := sidecarServer(t, testCaptureToken)
	app, appSeen := sidecarServer(t, "")
	rc := sidecarContext(trigger.URL, capture.URL, app.URL)
	ctx := context.Background()

	calls := []struct {
		name string
		call func() error
		seen func() []string
		want string
	}{
		{"publish", func() error {
			_, err := ExecutePublish(ctx, &scenario.Step{Exchange: "x", RoutingKey: "k", Data: map[string]any{"a": 1}}, rc)
			return err
		}, triggerSeen, "Bearer " + testTriggerToken},
		{"republish", func() error {
			_, err := executeRepublish(ctx, &scenario.Step{Ref: "original", Exchange: "x", RoutingKey: "k"}, rc)
			return err
		}, triggerSeen, "Bearer " + testTriggerToken},
		{"not-captured", func() error {
			_, err := executeNotCaptured(ctx, &scenario.Step{QuietPeriod: "1ms", Captured: &scenario.CapturedQuery{Exchange: "x"}}, rc)
			return err
		}, captureSeen, "Bearer " + testCaptureToken},
		{"captured probe", func() error {
			res, err := probeCaptured(ctx, &scenario.Step{Captured: &scenario.CapturedQuery{Exchange: "x"}}, rc)
			return probeError(res, err)
		}, captureSeen, "Bearer " + testCaptureToken},
		{"http probe of event-trigger", func() error {
			res, err := probeHTTP(ctx, &scenario.Step{Target: "event-trigger", HTTP: &scenario.HTTPSource{Path: "/status"}}, rc)
			return probeError(res, err)
		}, triggerSeen, "Bearer " + testTriggerToken},
		{"http probe of event-capture", func() error {
			res, err := probeHTTP(ctx, &scenario.Step{Target: "event-capture", HTTP: &scenario.HTTPSource{Path: "/status"}}, rc)
			return probeError(res, err)
		}, captureSeen, "Bearer " + testCaptureToken},
		{"http probe of the app", func() error {
			res, err := probeHTTP(ctx, &scenario.Step{Target: "app", HTTP: &scenario.HTTPSource{Path: "/status"}}, rc)
			return probeError(res, err)
		}, appSeen, "Bearer app-token"},
	}

	for _, tc := range calls {
		t.Run(tc.name, func(t *testing.T) {
			before := len(tc.seen())
			if err := tc.call(); err != nil {
				t.Fatalf("call: %v", err)
			}
			seen := tc.seen()[before:]
			if len(seen) == 0 {
				t.Fatal("the call reached no server")
			}
			for _, got := range seen {
				if got != tc.want {
					t.Errorf("Authorization = %q, want %q", got, tc.want)
				}
			}
		})
	}
}

// probeError turns a probe answer other than 200 into an error, so the table
// above can treat a probe like a step.
func probeError(res *ProbeResult, err error) error {
	if err != nil {
		return err
	}
	if res.Err != nil {
		return res.Err
	}
	if res.StatusCode != http.StatusOK {
		return &statusError{code: res.StatusCode}
	}
	return nil
}

type statusError struct{ code int }

func (e *statusError) Error() string { return http.StatusText(e.code) }

func TestExecuteNotCaptured_CaptureRejectsTheToken_NamesTheStatus(t *testing.T) {
	capture, _ := sidecarServer(t, "another-token")
	rc := sidecarContext("http://unused", capture.URL, "http://unused")

	_, err := executeNotCaptured(context.Background(), &scenario.Step{QuietPeriod: "1ms", Captured: &scenario.CapturedQuery{Exchange: "x"}}, rc)
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("error = %v, want one that names status 401", err)
	}
}
