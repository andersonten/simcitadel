package runner

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/andersonten/simcitadel/internal/config"
)

// webhookHeaders returns the headers of the first action under key, or nil.
func webhookHeaders(t *testing.T, raw json.RawMessage, key string) map[string]any {
	t.Helper()
	var mapping map[string]json.RawMessage
	if err := json.Unmarshal(raw, &mapping); err != nil {
		t.Fatalf("decode mapping: %v", err)
	}
	var actions []struct {
		Parameters struct {
			Headers map[string]any `json:"headers"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(mapping[key], &actions); err != nil {
		t.Fatalf("decode %s: %v", key, err)
	}
	if len(actions) == 0 {
		t.Fatalf("mapping has no %s", key)
	}
	return actions[0].Parameters.Headers
}

func webhookMapping(key, name, url, headers string) json.RawMessage {
	params := `"method":"POST","url":"` + url + `","body":"{}"`
	if headers != "" {
		params += `,"headers":` + headers
	}
	return json.RawMessage(`{"request":{"method":"GET","url":"/x"},"response":{"status":200},"` +
		key + `":[{"name":"` + name + `","parameters":{` + params + `}}]}`)
}

func TestAuthorizeTriggerWebhooks_TriggerToken_SetsTheHeaderOnTriggerWebhooksOnly(t *testing.T) {
	const want = "Bearer t0ken"
	cases := []struct {
		name     string
		key      string
		action   string
		url      string
		headers  string
		wantAuth any
	}{
		{"publish webhook without headers", "postServeActions", "webhook", "http://event-trigger:8080/publish", "", want},
		{"publish webhook with a content type", "postServeActions", "webhook", "http://event-trigger:8080/publish", `{"Content-Type":"application/json"}`, want},
		{"publish-sequence webhook", "postServeActions", "webhook", "http://event-trigger:8080/publish-sequence", "", want},
		{"publish webhook with a query", "postServeActions", "webhook", "http://event-trigger:8080/publish?x=1", "", want},
		{"serve event listener", "serveEventListeners", "webhook", "{{systemValue key='TRIGGER'}}/publish", "", want},
		{"webhook to another service", "postServeActions", "webhook", "http://app:8080/callback", "", nil},
		{"webhook to a publish prefix", "postServeActions", "webhook", "http://app:8080/publisher", "", nil},
		{"another action", "postServeActions", "delay", "http://event-trigger:8080/publish", "", nil},
		{"own authorization header", "postServeActions", "webhook", "http://event-trigger:8080/publish", `{"authorization":"Bearer mine"}`, nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := webhookMapping(tc.key, tc.action, tc.url, tc.headers)
			out, err := authorizeTriggerWebhooks("t0ken", []json.RawMessage{in})
			if err != nil {
				t.Fatalf("authorizeTriggerWebhooks: %v", err)
			}
			headers := webhookHeaders(t, out[0], tc.key)
			if got := headers["Authorization"]; got != tc.wantAuth {
				t.Errorf("Authorization = %v, want %v", got, tc.wantAuth)
			}
			if tc.headers != "" {
				var before map[string]any
				_ = json.Unmarshal([]byte(tc.headers), &before)
				for k, v := range before {
					if headers[k] != v {
						t.Errorf("header %s = %v, want the original %v", k, headers[k], v)
					}
				}
			}
		})
	}
}

func TestAuthorizeTriggerWebhooks_NoToken_KeepsTheMappingAsWritten(t *testing.T) {
	in := webhookMapping("postServeActions", "webhook", "http://event-trigger:8080/publish", "")
	out, err := authorizeTriggerWebhooks("", []json.RawMessage{in})
	if err != nil {
		t.Fatalf("authorizeTriggerWebhooks: %v", err)
	}
	if string(out[0]) != string(in) {
		t.Errorf("mapping = %s, want the input unchanged", out[0])
	}
}

func TestLoadWireMockStubs_TriggerToken_ReachesTheImportedWebhook(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "mappings", "loop.json"),
		string(webhookMapping("postServeActions", "webhook", "http://event-trigger:8080/publish", "")))

	server, capture := newWireMockAdminStub(t)
	cfg := configForStubDir(server.URL, dir)
	cfg.Targets.EventTrigger = &config.EventTriggerTarget{URL: "http://event-trigger:8080", Token: "t0ken"}

	if err := LoadWireMockStubs(context.Background(), cfg, server.Client()); err != nil {
		t.Fatalf("LoadWireMockStubs: %v", err)
	}
	headers := webhookHeaders(t, capture.imports[0].Mappings[0], "postServeActions")
	if got := headers["Authorization"]; got != "Bearer t0ken" {
		t.Errorf("imported Authorization = %v, want Bearer t0ken", got)
	}
}
