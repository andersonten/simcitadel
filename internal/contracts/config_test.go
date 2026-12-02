package contracts

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andersonten/simcitadel/internal/config"
)

// loadConfig writes a citadel.yaml with the given contracts block into dir and
// loads it.
func loadConfig(t *testing.T, dir, contracts string) *config.CitadelConfig {
	t.Helper()
	path := filepath.Join(dir, "citadel.yaml")
	body := "version: 1\nenvironment:\n  name: local\npaths:\n  wiremock: wiremock\n  payloads: payloads\ncontracts:\n" + contracts
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	return cfg
}

func TestParseEntityRef_EveryForm_AppliesTheDefaults(t *testing.T) {
	cases := []struct {
		in   string
		want EntityRef
	}{
		{"journal-api", EntityRef{"api", "default", "journal-api"}},
		{"team/journal-api", EntityRef{"api", "team", "journal-api"}},
		{"api:journal-api", EntityRef{"api", "default", "journal-api"}},
		{"API:team/journal-api", EntityRef{"API", "team", "journal-api"}},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, err := ParseEntityRef(tc.in)
			if err != nil {
				t.Fatalf("ParseEntityRef(%q) returned error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("ParseEntityRef(%q) = %+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseEntityRef_MalformedRef_ReturnsAnError(t *testing.T) {
	for _, in := range []string{"", "api:", ":name", "a/b/c", "ns/", "api:ns/", "a:b:c"} {
		if _, err := ParseEntityRef(in); err == nil {
			t.Errorf("ParseEntityRef(%q) returned no error", in)
		}
	}
}

func TestResolve_ValidBlock_ResolvesEveryEntry(t *testing.T) {
	dir := t.TempDir()
	cfg := loadConfig(t, dir, `  apis:
    - name: journal-api
      backstage: journal-api
      pathPrefix: /journal
    - name: gateway
      introspect:
        url: "${GATEWAY_URL}"
`)

	s, err := Resolve(cfg)
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	if s.Dir != filepath.Join(dir, "contracts") {
		t.Errorf("Dir = %q", s.Dir)
	}
	if len(s.APIs) != 2 {
		t.Fatalf("APIs has %d entries, want 2", len(s.APIs))
	}
	if s.APIs[0].Backstage == nil || s.APIs[0].Backstage.String() != "api:default/journal-api" {
		t.Errorf("APIs[0].Backstage = %v", s.APIs[0].Backstage)
	}
	if s.APIs[1].Introspect == nil {
		t.Error("APIs[1] has no introspect source")
	}
}

func TestResolve_NoContractsBlock_ReturnsNil(t *testing.T) {
	path := filepath.Join(t.TempDir(), "citadel.yaml")
	if err := os.WriteFile(path, []byte("version: 1\nenvironment:\n  name: local\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Resolve(cfg)
	if err != nil || s != nil {
		t.Errorf("Resolve = %v, %v, want nil, nil", s, err)
	}
}

// TestResolve_InvalidEntry_IsInvalidInput holds every rule of section 4 of
// docs/contracts-design.md that the configuration alone decides.
func TestResolve_InvalidEntry_IsInvalidInput(t *testing.T) {
	cases := []struct {
		name string
		apis string
		want string
	}{
		{"no name", "    - backstage: a\n", "name"},
		{"unsafe name", "    - name: ../a\n      backstage: a\n", "name"},
		{"lock file name", "    - name: contracts.lock\n      backstage: a\n", "name"},
		{"duplicate name", "    - name: a\n      backstage: a\n    - name: a\n      backstage: b\n", "unique"},
		{"no source", "    - name: a\n", "exactly one source"},
		{"two sources", "    - name: a\n      backstage: a\n      introspect:\n        url: x\n", "exactly one source"},
		{"bad entity ref", "    - name: a\n      backstage: a/b/c\n", "entity ref"},
		{"introspect without url", "    - name: a\n      introspect:\n        headers: {}\n", "introspect.url"},
		{"introspect url default", "    - name: a\n      introspect:\n        url: \"${G:-https://gateway}\"\n", "default reference"},
		{"bad payloadScope", "    - name: a\n      backstage: a\n      payloadScope: body\n", "payloadScope"},
		{"pathPrefix on introspect", "    - name: a\n      introspect:\n        url: x\n      pathPrefix: /a\n", "pathPrefix"},
		{"payloadScope on introspect", "    - name: a\n      introspect:\n        url: x\n      payloadScope: data\n", "payloadScope"},
		{"keys of two types", "    - name: a\n      backstage: a\n      pathPrefix: /a\n      stubPath: /graphql\n", "type"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := loadConfig(t, t.TempDir(), "  apis:\n"+tc.apis)
			_, err := Resolve(cfg)
			var invalid *InvalidError
			if !errors.As(err, &invalid) {
				t.Fatalf("Resolve error = %v, want an InvalidError", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

// TestAPICheckType_KeyOnTheWrongType_IsInvalidInput holds the rule that a
// type-specific key on another type is exit 2, once the type is known.
func TestAPICheckType_KeyOnTheWrongType_IsInvalidInput(t *testing.T) {
	cases := []struct {
		name string
		api  API
		typ  string
		ok   bool
	}{
		{"pathPrefix on openapi", API{Name: "a", PathPrefix: "/a"}, TypeOpenAPI, true},
		{"pathPrefix on asyncapi", API{Name: "a", PathPrefix: "/a"}, TypeAsyncAPI, false},
		{"payloadScope on asyncapi", API{Name: "a", PayloadScope: ScopeData}, TypeAsyncAPI, true},
		{"payloadScope on graphql", API{Name: "a", PayloadScope: ScopeData}, TypeGraphQL, false},
		{"stubPath on graphql", API{Name: "a", StubPath: "/gql"}, TypeGraphQL, true},
		{"stubPath on openapi", API{Name: "a", StubPath: "/gql"}, TypeOpenAPI, false},
		{"unsupported type", API{Name: "a"}, "grpc", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.api.CheckType(tc.typ)
			if tc.ok && err != nil {
				t.Errorf("CheckType(%q) = %v, want nil", tc.typ, err)
			}
			var invalid *InvalidError
			if !tc.ok && !errors.As(err, &invalid) {
				t.Errorf("CheckType(%q) = %v, want an InvalidError", tc.typ, err)
			}
		})
	}
}
