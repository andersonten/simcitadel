package config

import (
	"path/filepath"
	"strings"
	"testing"
)

const contractsConfig = `version: 1
environment:
  name: local
contracts:
  dir: ./upstream
  strict: true
  backstage:
    url: "${CITADEL_TEST_BACKSTAGE_URL}"
    token: "${CITADEL_TEST_BACKSTAGE_TOKEN}"
  apis:
    - name: journal-configuration-api
      backstage: api:default/journal-configuration-api
      pathPrefix: /journal-configuration
    - name: journal-configuration-events
      backstage: journal-configuration-events
      payloadScope: auto
    - name: gateway
      introspect:
        url: "${CITADEL_TEST_GATEWAY_URL}"
        headers:
          Authorization: "Bearer ${CITADEL_TEST_GATEWAY_TOKEN}"
      stubPath: /graphql
`

// TestLoad_ContractsBlock_DecodesEveryKey proves the block of
// docs/contracts-design.md section 4 reaches the decoded configuration.
func TestLoad_ContractsBlock_DecodesEveryKey(t *testing.T) {
	path := writeConfig(t, contractsConfig)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	c := cfg.Contracts
	if c == nil {
		t.Fatal("contracts block is nil")
	}
	if !c.Strict {
		t.Error("strict = false, want true")
	}
	if len(c.APIs) != 3 {
		t.Fatalf("apis has %d entries, want 3", len(c.APIs))
	}
	if c.APIs[0].PathPrefix != "/journal-configuration" {
		t.Errorf("apis[0].pathPrefix = %q", c.APIs[0].PathPrefix)
	}
	if c.APIs[1].PayloadScope != "auto" {
		t.Errorf("apis[1].payloadScope = %q", c.APIs[1].PayloadScope)
	}
	if c.APIs[2].Introspect == nil || c.APIs[2].StubPath != "/graphql" {
		t.Errorf("apis[2] = %+v, want an introspect source and a stubPath", c.APIs[2])
	}
	if want := filepath.Join(filepath.Dir(path), "upstream"); cfg.ContractsDir() != want {
		t.Errorf("ContractsDir() = %q, want %q", cfg.ContractsDir(), want)
	}
}

// TestLoad_ContractSourceReferences_StayUninterpolated proves validate needs no
// token. Section 4 of docs/contracts-design.md gives the source values to
// contracts pull alone, so an unset variable there must not fail the load.
func TestLoad_ContractSourceReferences_StayUninterpolated(t *testing.T) {
	path := writeConfig(t, contractsConfig)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load with every contract variable unset returned error: %v", err)
	}

	c := cfg.Contracts
	checks := map[string][2]string{
		"backstage.url":   {c.Backstage.URL, "${CITADEL_TEST_BACKSTAGE_URL}"},
		"backstage.token": {c.Backstage.Token, "${CITADEL_TEST_BACKSTAGE_TOKEN}"},
		"introspect.url":  {c.APIs[2].Introspect.URL, "${CITADEL_TEST_GATEWAY_URL}"},
		"introspect.headers.Authorization": {
			c.APIs[2].Introspect.Headers["Authorization"], "Bearer ${CITADEL_TEST_GATEWAY_TOKEN}",
		},
	}
	for name, pair := range checks {
		if pair[0] != pair[1] {
			t.Errorf("%s = %q, want the reference %q", name, pair[0], pair[1])
		}
	}
}

// TestLoad_ContractsWithoutDir_TakesTheDefault holds the default of section 4.
func TestLoad_ContractsWithoutDir_TakesTheDefault(t *testing.T) {
	path := writeConfig(t, `version: 1
environment:
  name: local
contracts:
  apis:
    - name: events
      backstage: events
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if want := filepath.Join(filepath.Dir(path), "contracts"); cfg.ContractsDir() != want {
		t.Errorf("ContractsDir() = %q, want %q", cfg.ContractsDir(), want)
	}
}

// TestLoad_ContractsUnknownKey_IsRejected holds rule 4 of SDD section 5.2 on
// every level of the contracts block.
func TestLoad_ContractsUnknownKey_IsRejected(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"block", "contracts:\n  dirr: x\n", `"dirr"`},
		{"backstage", "contracts:\n  backstage:\n    tokn: x\n", `"tokn"`},
		{"api entry", "contracts:\n  apis:\n    - name: a\n      backstag: a\n", `"backstag"`},
		{"introspect", "contracts:\n  apis:\n    - name: a\n      introspect:\n        uri: x\n", `"uri"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeConfig(t, "version: 1\nenvironment:\n  name: local\n"+tc.body)
			_, err := Load(path)
			if err == nil {
				t.Fatal("Load accepted an unknown key")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not name the key %s", err, tc.want)
			}
		})
	}
}

// TestLoad_BackstageURLWithDefaultReference_IsRejected holds rule 2 of SDD
// section 5.2 on the Backstage address.
func TestLoad_BackstageURLWithDefaultReference_IsRejected(t *testing.T) {
	path := writeConfig(t, `version: 1
environment:
  name: local
contracts:
  backstage:
    url: "${BACKSTAGE_URL:-https://backstage.example.org}"
`)
	if _, err := Load(path); err == nil {
		t.Fatal("Load accepted a default reference in contracts.backstage.url")
	}
}

// TestInterpolate_SetAndUnsetVariables_ResolvesOrNamesTheVariable proves the
// resolution that contracts pull applies to a deferred value.
func TestInterpolate_SetAndUnsetVariables_ResolvesOrNamesTheVariable(t *testing.T) {
	t.Setenv("CITADEL_TEST_SET", "value")

	got, err := Interpolate("Bearer ${CITADEL_TEST_SET}")
	if err != nil || got != "Bearer value" {
		t.Errorf("Interpolate = %q, %v, want %q", got, err, "Bearer value")
	}

	_, err = Interpolate("${CITADEL_TEST_UNSET_VARIABLE}")
	if err == nil || !strings.Contains(err.Error(), "CITADEL_TEST_UNSET_VARIABLE") {
		t.Errorf("Interpolate of an unset variable = %v, want an error that names it", err)
	}
}
