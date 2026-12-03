package config

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sidecarTokenConfig = `version: 1
environment:
  name: local
targets:
  event-trigger:
    url: "${CITADEL_TEST_TRIGGER_URL}"
    token: "${CITADEL_TEST_TRIGGER_TOKEN}"
  event-capture:
    url: "${CITADEL_TEST_CAPTURE_URL}"
    token: "${CITADEL_TEST_CAPTURE_TOKEN}"
`

func writeSidecarTokenConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "citadel.yaml")
	if err := os.WriteFile(path, []byte(sidecarTokenConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoad_SidecarTokens_ResolveFromTheEnvironment(t *testing.T) {
	t.Setenv("CITADEL_TEST_TRIGGER_URL", "http://trigger")
	t.Setenv("CITADEL_TEST_CAPTURE_URL", "http://capture")
	t.Setenv("CITADEL_TEST_TRIGGER_TOKEN", "trigger-secret")
	t.Setenv("CITADEL_TEST_CAPTURE_TOKEN", "capture-secret")

	cfg, err := Load(writeSidecarTokenConfig(t))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := cfg.Targets.EventTrigger.Token; got != "trigger-secret" {
		t.Errorf("event-trigger token = %q, want trigger-secret", got)
	}
	if got := cfg.Targets.EventCapture.Token; got != "capture-secret" {
		t.Errorf("event-capture token = %q, want capture-secret", got)
	}
	if got := cfg.Raw().Targets.EventTrigger.Token; got != "${CITADEL_TEST_TRIGGER_TOKEN}" {
		t.Errorf("the raw event-trigger token = %q, want the reference as written", got)
	}
}

func TestLoad_SidecarTokenVariableUnset_NamesTheVariable(t *testing.T) {
	t.Setenv("CITADEL_TEST_TRIGGER_URL", "http://trigger")
	t.Setenv("CITADEL_TEST_CAPTURE_URL", "http://capture")
	t.Setenv("CITADEL_TEST_CAPTURE_TOKEN", "capture-secret")

	_, err := Load(writeSidecarTokenConfig(t))
	if err == nil || !strings.Contains(err.Error(), "CITADEL_TEST_TRIGGER_TOKEN") {
		t.Fatalf("load error = %v, want one that names CITADEL_TEST_TRIGGER_TOKEN", err)
	}
}

func TestAuthorize_SidecarTargets_SetTheBearerHeader(t *testing.T) {
	cases := []struct {
		name      string
		authorize func(*http.Request)
		want      string
	}{
		{"trigger with a token", (&EventTriggerTarget{Token: "t1"}).Authorize, "Bearer t1"},
		{"trigger without a token", (&EventTriggerTarget{}).Authorize, ""},
		{"nil trigger", (*EventTriggerTarget)(nil).Authorize, ""},
		{"capture with a token", (&EventCaptureTarget{Token: "c1"}).Authorize, "Bearer c1"},
		{"capture without a token", (&EventCaptureTarget{}).Authorize, ""},
		{"nil capture", (*EventCaptureTarget)(nil).Authorize, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/captured", nil)
			tc.authorize(req)
			if got := req.Header.Get("Authorization"); got != tc.want {
				t.Errorf("Authorization = %q, want %q", got, tc.want)
			}
		})
	}
}
