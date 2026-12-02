package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andersonten/simcitadel/internal/config"
	"github.com/andersonten/simcitadel/internal/diagnostics"
)

func TestRunReport_ContractCredentials_AreNotInTheBundle(t *testing.T) {
	t.Setenv("CITADEL_TEST_BACKSTAGE_TOKEN", "backstage-secret-value")
	t.Setenv("CITADEL_TEST_GATEWAY_TOKEN", "gateway-secret-value")
	t.Setenv("CITADEL_TEST_GATEWAY_KEY", "gateway-key-value")
	dir := t.TempDir()
	path := filepath.Join(dir, "citadel.yaml")
	body := `version: 1
environment:
  name: local
contracts:
  backstage:
    url: https://backstage.example.org
    token: "${CITADEL_TEST_BACKSTAGE_TOKEN}"
  apis:
    - name: gateway
      introspect:
        url: https://gateway.example.org/graphql
        headers:
          Authorization: "Bearer ${CITADEL_TEST_GATEWAY_TOKEN}"
          X-Api-Key: "${CITADEL_TEST_GATEWAY_KEY}"
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	report := diagnostics.Redact(runReport(RunConfig{Config: cfg}, "run", "pass", 0, time.Now(), time.Now(), nil))
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}

	for _, secret := range []string{"backstage-secret-value", "gateway-secret-value", "gateway-key-value", "CITADEL_TEST_GATEWAY_TOKEN"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("run.json holds %q: %s", secret, data)
		}
	}
	if !strings.Contains(string(data), "backstage.example.org") {
		t.Errorf("run.json has no contracts block: %s", data)
	}
}

const contractsTestSDL = "type Query { article: Article }\ntype Article { id: ID! }\n"

func TestCheckContracts_ResultKind_SelectsTheError(t *testing.T) {
	tests := []struct {
		name      string
		contracts string
		stub      string
		sdl       string
		want      string
	}{
		{
			name: "no contracts block",
		},
		{
			name:      "valid stub",
			contracts: "contracts:\n  apis:\n    - name: gateway\n      introspect:\n        url: \"${CITADEL_TEST_UNSET_GATEWAY}\"\n",
			stub:      `{"request": {"method": "POST", "urlPath": "/graphql"}, "response": {"jsonBody": {"data": {"article": {"id": "1"}}}}}`,
			sdl:       contractsTestSDL,
		},
		{
			name:      "finding",
			contracts: "contracts:\n  apis:\n    - name: gateway\n      introspect:\n        url: \"${CITADEL_TEST_UNSET_GATEWAY}\"\n",
			stub:      `{"request": {"method": "POST", "urlPath": "/graphql"}, "response": {"jsonBody": {"data": {"article": {"title": "T"}}}}}`,
			sdl:       contractsTestSDL,
			want:      "field is absent from type Article",
		},
		{
			name:      "warning",
			contracts: "contracts:\n  apis:\n    - name: gateway\n      introspect:\n        url: \"${CITADEL_TEST_UNSET_GATEWAY}\"\n",
			stub:      `{"request": {"method": "GET", "urlPath": "/health"}, "response": {"status": 200}}`,
			sdl:       contractsTestSDL,
		},
		{
			name:      "warning in strict mode",
			contracts: "contracts:\n  strict: true\n  apis:\n    - name: gateway\n      introspect:\n        url: \"${CITADEL_TEST_UNSET_GATEWAY}\"\n",
			stub:      `{"request": {"method": "GET", "urlPath": "/health"}, "response": {"status": 200}}`,
			sdl:       contractsTestSDL,
			want:      "no contract covers GET /health",
		},
		{
			name:      "missing contract file",
			contracts: "contracts:\n  apis:\n    - name: gateway\n      introspect:\n        url: \"${CITADEL_TEST_UNSET_GATEWAY}\"\n",
			want:      "citadel contracts pull",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, content string) {
				t.Helper()
				path := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write("citadel.yaml", "version: 1\nenvironment:\n  name: local\npaths:\n  wiremock: wiremock\n"+tt.contracts)
			if tt.stub != "" {
				write("wiremock/mappings/a.json", tt.stub)
			}
			if tt.sdl != "" {
				write("contracts/gateway.graphql", tt.sdl)
			}
			cfg, err := config.Load(filepath.Join(dir, "citadel.yaml"))
			if err != nil {
				t.Fatalf("load config: %v", err)
			}

			err = checkContracts(context.Background(), cfg, nil)

			if tt.want == "" {
				if err != nil {
					t.Fatalf("checkContracts: %v", err)
				}
				return
			}
			var invalid *InvalidInputError
			if !errors.As(err, &invalid) {
				t.Fatalf("err = %v, want an InvalidInputError", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %q, want it to contain %q", err, tt.want)
			}
			if ClassifyError(err) != ExitInvalidInput {
				t.Errorf("ClassifyError = %d, want %d", ClassifyError(err), ExitInvalidInput)
			}
		})
	}
}
