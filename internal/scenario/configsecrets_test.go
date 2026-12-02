package scenario

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andersonten/simcitadel/internal/config"
)

// writeConfig writes a citadel.yaml and returns its path.
func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "citadel.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

// TestValidateConfigSecrets_LoadedConfig guards the defect where the check ran
// after ${VAR} interpolation. At that point every correct reference already
// held its value, so a config that followed SDD section 5.3 was reported as
// holding a literal secret.
func TestValidateConfigSecrets_LoadedConfig_JudgesTheFileAsWritten(t *testing.T) {
	t.Setenv("CITADEL_TEST_DB_PASSWORD", "s3cr3t-value")
	t.Setenv("CITADEL_TEST_CLIENT_SECRET", "another-s3cr3t")

	cases := []struct {
		name        string
		body        string
		wantErrOn   string
		wantNoError bool
	}{
		{
			name: "dsn uses a variable reference",
			body: `version: 1
environment:
  name: local
targets:
  app-db:
    driver: postgres
    dsn: "postgres://citadel:${CITADEL_TEST_DB_PASSWORD}@localhost:5432/citadel"
`,
			wantNoError: true,
		},
		{
			name: "dsn holds a literal password",
			body: `version: 1
environment:
  name: local
targets:
  app-db:
    driver: postgres
    dsn: "postgres://citadel:hunter2@localhost:5432/citadel"
`,
			wantErrOn: "app-db",
		},
		{
			name: "client secret uses a variable reference",
			body: `version: 1
environment:
  name: local
auth:
  default:
    tokenUrl: "https://auth.example.com/token"
    clientId: "citadel"
    clientSecret: "${CITADEL_TEST_CLIENT_SECRET}"
`,
			wantNoError: true,
		},
		{
			name: "client secret holds a literal value",
			body: `version: 1
environment:
  name: local
auth:
  default:
    tokenUrl: "https://auth.example.com/token"
    clientId: "citadel"
    clientSecret: "hunter2"
`,
			wantErrOn: "clientSecret",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := config.Load(writeConfig(t, tc.body))
			if err != nil {
				t.Fatalf("config.Load returned error: %v", err)
			}

			errs := ValidateConfigSecrets(cfg)

			if tc.wantNoError {
				if len(errs) > 0 {
					t.Fatalf("ValidateConfigSecrets reported %d error(s) for a config that uses a ${VAR} reference: %v", len(errs), errs)
				}
				return
			}

			found := false
			for _, e := range errs {
				if strings.Contains(e.Error(), tc.wantErrOn) {
					found = true
				}
			}
			if !found {
				t.Fatalf("ValidateConfigSecrets did not report %q; errors: %v", tc.wantErrOn, errs)
			}
		})
	}
}

// TestValidateConfigSecrets_LoadedConfig_DoesNotLeakTheSecret confirms an
// error message names the field and not the value.
func TestValidateConfigSecrets_LiteralSecret_IsNotEchoedInTheError(t *testing.T) {
	const literal = "hunter2-do-not-echo"

	cfg, err := config.Load(writeConfig(t, `version: 1
environment:
  name: local
targets:
  app-db:
    driver: postgres
    dsn: "postgres://citadel:`+literal+`@localhost:5432/citadel"
`))
	if err != nil {
		t.Fatalf("config.Load returned error: %v", err)
	}

	for _, e := range ValidateConfigSecrets(cfg) {
		if strings.Contains(e.Error(), literal) {
			t.Errorf("error message echoes the secret: %v", e)
		}
	}
}

// TestValidateConfigSecrets_ContractCredentials_FollowSection53 holds section 4
// of docs/contracts-design.md: the Backstage token and a credential header of an
// introspect source follow SDD section 5.3. A header with no credential name,
// for example Accept, can hold a literal value.
func TestValidateConfigSecrets_ContractCredentials_FollowSection53(t *testing.T) {
	cases := []struct {
		name      string
		contracts string
		wantErrOn string
	}{
		{
			name: "every credential is a reference",
			contracts: `  backstage:
    token: "${BACKSTAGE_TOKEN}"
  apis:
    - name: gateway
      introspect:
        url: "${GATEWAY_URL}"
        headers:
          Authorization: "Bearer ${GATEWAY_TOKEN}"
          Accept: application/json
`,
		},
		{
			name: "a literal Backstage token",
			contracts: `  backstage:
    token: abc123
`,
			wantErrOn: "contracts.backstage",
		},
		{
			name: "a literal credential header",
			contracts: `  apis:
    - name: gateway
      introspect:
        url: "${GATEWAY_URL}"
        headers:
          X-Api-Key: abc123
`,
			wantErrOn: `"gateway"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := config.Load(writeConfig(t, "version: 1\nenvironment:\n  name: local\ncontracts:\n"+tc.contracts))
			if err != nil {
				t.Fatalf("load config: %v", err)
			}
			errs := ValidateConfigSecrets(cfg)
			if tc.wantErrOn == "" {
				for _, e := range errs {
					t.Errorf("unexpected error: %v", e)
				}
				return
			}
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), tc.wantErrOn) {
				t.Errorf("errors = %v, want one that names %s", errs, tc.wantErrOn)
			}
		})
	}
}

// TestValidateConfigSecrets_SidecarTokens_FollowSection53 holds the bearer
// tokens of SDD section 3.3 to the ${VAR} rule of SDD section 5.3.
func TestValidateConfigSecrets_SidecarTokens_FollowSection53(t *testing.T) {
	t.Setenv("CITADEL_TEST_TRIGGER_TOKEN", "trigger-value")
	t.Setenv("CITADEL_TEST_CAPTURE_TOKEN", "capture-value")

	cases := []struct {
		name      string
		trigger   string
		capture   string
		wantErrOn []string
	}{
		{name: "both tokens are references", trigger: "${CITADEL_TEST_TRIGGER_TOKEN}", capture: "${CITADEL_TEST_CAPTURE_TOKEN}"},
		{name: "no token is set"},
		{name: "a literal trigger token", trigger: "abc123", capture: "${CITADEL_TEST_CAPTURE_TOKEN}", wantErrOn: []string{"targets.event-trigger"}},
		{name: "a literal capture token", trigger: "${CITADEL_TEST_TRIGGER_TOKEN}", capture: "abc123", wantErrOn: []string{"targets.event-capture"}},
		{name: "two literal tokens", trigger: "abc123", capture: "def456", wantErrOn: []string{"targets.event-trigger", "targets.event-capture"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := "version: 1\nenvironment:\n  name: local\ntargets:\n" +
				"  event-trigger:\n    url: http://trigger\n" + tokenLine(tc.trigger) +
				"  event-capture:\n    url: http://capture\n" + tokenLine(tc.capture)
			cfg, err := config.Load(writeConfig(t, body))
			if err != nil {
				t.Fatalf("load config: %v", err)
			}
			errs := ValidateConfigSecrets(cfg)
			if len(errs) != len(tc.wantErrOn) {
				t.Fatalf("errors = %v, want %d", errs, len(tc.wantErrOn))
			}
			for i, want := range tc.wantErrOn {
				if !strings.Contains(errs[i].Error(), want) {
					t.Errorf("error %d = %v, want one that names %s", i, errs[i], want)
				}
				for _, literal := range []string{tc.trigger, tc.capture} {
					if strings.Contains(errs[i].Error(), literal) {
						t.Errorf("error %d echoes the token: %v", i, errs[i])
					}
				}
			}
		})
	}
}

func tokenLine(token string) string {
	if token == "" {
		return ""
	}
	return "    token: \"" + token + "\"\n"
}
