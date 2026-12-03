//go:build integration

package integration

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andersonten/simcitadel/internal/config"
	"github.com/andersonten/simcitadel/internal/runner"
)

// This file holds the acceptance of issue 20. With a token on the trigger and
// on the capture service, a request without the token gets 401, and a run
// that carries both tokens passes.

const (
	tokenExchange   = "tokens.events"
	tokenTrigger    = "trigger-integration-token"
	tokenCapture    = "capture-integration-token"
	tokenEnvName    = "tokens"
	tokenRoutingKey = "tokens.Created.1.0.0"
)

const tokenScenario = `name: sidecar-tokens
steps:
  - name: publish through the guarded trigger
    type: event/publish
    exchange: ` + tokenExchange + `
    routingKey: ` + tokenRoutingKey + `
    data:
      specversion: "1.0"
      type: Tokens.Created
      source: integration
      id: "{{ uuid }}"
      version: "1.0.0"
      data:
        value: 1

  - name: the guarded capture service holds the event
    type: await
    captured:
      exchange: ` + tokenExchange + `
      eventType: Tokens.Created
    expect:
      countAtLeast: 1
    retry:
      until: pass
      timeout: 10s
      interval: 100ms

  - name: the guarded capture service holds no other event
    type: event/not-captured
    captured:
      exchange: ` + tokenExchange + `
      eventType: Tokens.Other
    quietPeriod: 200ms
`

func TestRun_SidecarTokens_PassesWithTheTokensAndRejectsARequestWithout(t *testing.T) {
	amqpURL, httpURL := startRabbitWithManagement(t)
	ch := channel(t, dial(t, amqpURL))
	if err := ch.ExchangeDeclare(tokenExchange, "topic", true, false, false, false, nil); err != nil {
		t.Fatalf("declare %s: %v", tokenExchange, err)
	}
	marker := config.DefaultNamePrefix + "environment." + tokenEnvName
	if err := ch.ExchangeDeclare(marker, "fanout", true, false, false, false, nil); err != nil {
		t.Fatalf("declare %s: %v", marker, err)
	}
	unroutable := config.DefaultNamePrefix + "unroutable"
	if _, err := ch.QueueDeclare(unroutable, true, false, false, false, nil); err != nil {
		t.Fatalf("declare %s: %v", unroutable, err)
	}

	triggerURL := startTriggerServerWithToken(t, amqpURL, 100, tokenTrigger).URL
	captureURL, _ := startCaptureServiceWithToken(t, amqpURL, config.DefaultNamePrefix, tokenCapture, tokenExchange)

	unauthorized := []struct{ method, url string }{
		{http.MethodPost, triggerURL + "/publish"},
		{http.MethodPost, triggerURL + "/budget/reset"},
		{http.MethodGet, captureURL + "/captured"},
		{http.MethodDelete, captureURL + "/captured"},
	}
	for _, call := range unauthorized {
		req, err := http.NewRequest(call.method, call.url, nil)
		if err != nil {
			t.Fatalf("build %s %s: %v", call.method, call.url, err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", call.method, call.url, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s without a token = %d, want 401", call.method, call.url, resp.StatusCode)
		}
	}

	scenarioPath := filepath.Join(t.TempDir(), "tokens.yaml")
	if err := os.WriteFile(scenarioPath, []byte(tokenScenario), 0o600); err != nil {
		t.Fatalf("write scenario: %v", err)
	}

	cases := []struct {
		name         string
		captureToken string
		wantCode     int
		wantLog      string
	}{
		{"the tokens on both sides", tokenCapture, runner.ExitSuccess, ""},
		{"a wrong capture token", "another-token", runner.ExitEnvironment, "status 401"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			orig := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(orig) })

			cfg := &config.CitadelConfig{
				Version:     1,
				Environment: config.EnvironmentConfig{Name: tokenEnvName, AllowReset: true},
				Targets: config.TargetsConfig{
					RabbitMQ:     &config.RabbitMQTarget{AMQPURL: amqpURL, ManagementURL: httpURL},
					EventTrigger: &config.EventTriggerTarget{URL: triggerURL, Token: tokenTrigger},
					EventCapture: &config.EventCaptureTarget{URL: captureURL, Token: tc.captureToken},
				},
				Capture: config.CaptureConfig{Exchanges: []config.CaptureExchange{{Name: tokenExchange}}},
			}
			code := runner.Run(context.Background(), runner.RunConfig{
				ScenarioPaths: []string{scenarioPath},
				Config:        cfg,
				Output:        "json",
			})
			if code != tc.wantCode {
				t.Fatalf("exit = %d, want %d\nlogs:\n%s", code, tc.wantCode, logs.String())
			}
			if !strings.Contains(logs.String(), tc.wantLog) {
				t.Errorf("the logs do not name %q:\n%s", tc.wantLog, logs.String())
			}
		})
	}
}
