package contracts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andersonten/simcitadel/internal/config"
	"github.com/andersonten/simcitadel/internal/scenario"
)

// baseContracts is a contracts block with one contract of each type.
const baseContracts = `  apis:
    - name: gateway
      introspect:
        url: "${CITADEL_TEST_GATEWAY_URL}"
    - name: events
      backstage: events
    - name: journal
      backstage: journal
`

// writeProject writes files into a new project directory and loads its
// config with the given contracts block. Every contract fixture is copied in,
// so a test names only the files it adds.
func writeProject(t *testing.T, contracts string, files map[string]string) (*config.CitadelConfig, string) {
	t.Helper()
	dir := t.TempDir()
	for name, fixture := range map[string]string{
		"contracts/gateway.graphql": "gateway.graphql",
		"contracts/events.yaml":     "events.yaml",
		"contracts/journal.yaml":    "journal-api.yaml",
	} {
		data, err := os.ReadFile(filepath.Join("testdata", fixture))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, name), string(data))
	}
	for name, content := range files {
		writeFile(t, filepath.Join(dir, name), content)
	}
	return loadConfig(t, dir, contracts), dir
}

// writeFile writes content to path and creates the parent directory.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// findingStrings returns every finding of a result as text.
func findingStrings(r *Result) []string {
	var out []string
	for _, f := range r.Findings {
		out = append(out, f.String())
	}
	return out
}

// warningStrings returns every coverage warning of a result as text.
func warningStrings(r *Result) []string {
	var out []string
	for _, w := range r.Warnings {
		out = append(out, w.String())
	}
	return out
}

const validGraphQLStub = `{
  "request": {"method": "POST", "urlPath": "/graphql"},
  "response": {"status": 200, "jsonBody": {"data": {"article": {"__typename": "Article", "id": "1", "title": "T"}}}}
}`

const validRESTStub = `{
  "request": {"method": "GET", "urlPath": "/configs/7"},
  "response": {"status": 200, "jsonBody": {"id": 7, "name": "n"}}
}`

// legacyPayload is a payload template that reads a variable, a template
// function, and a message reference that has no value at validation time.
const legacyPayload = `{
  "type": "Article-Submitted",
  "id": "{{ uuid }}",
  "data": {"articleId": {{ .articleId }}, "spaceId": "{{ .spaceId }}", "parent": {{ .submitted.body.data.articleId }}}
}`

// publishScenario returns a scenario with one event/publish step.
func publishScenario(exchange, dataFile string, data any, vars map[string]any) *scenario.Scenario {
	return &scenario.Scenario{
		Name:      "s",
		Variables: vars,
		Steps: []scenario.Step{{
			Name: "publish", Type: "event/publish", Exchange: exchange, RoutingKey: "rk",
			DataFile: dataFile, Data: data,
		}},
	}
}

func TestValidate_NoContractsBlock_ReturnsNil(t *testing.T) {
	path := filepath.Join(t.TempDir(), "citadel.yaml")
	writeFile(t, path, "version: 1\nenvironment:\n  name: local\n")
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Validate(context.Background(), cfg, nil)
	if err != nil || r != nil {
		t.Errorf("Validate = %v, %v, want nil, nil", r, err)
	}
}

// TestValidate_BadContractSet_IsInvalidInput holds the exit 2 cases of
// sections 4 and 6 of docs/contracts-design.md that the contract files decide.
func TestValidate_BadContractSet_IsInvalidInput(t *testing.T) {
	cases := []struct {
		name      string
		contracts string
		files     map[string]string
		want      string
	}{
		{"missing file", baseContracts + "    - name: absent\n      backstage: absent\n", nil, "citadel contracts pull"},
		{"two files for one entry", baseContracts, map[string]string{"contracts/events.json": `{"asyncapi": "2.6.0"}`}, "more than one file"},
		{"key on the wrong type", "  apis:\n    - name: events\n      backstage: events\n      pathPrefix: /x\n", nil, "pathPrefix does not apply"},
		{"unrecognized document", "  apis:\n    - name: other\n      backstage: other\n", map[string]string{"contracts/other.yaml": "kind: Pod\n"}, "not an OpenAPI, AsyncAPI or GraphQL document"},
		{"graphql file for an openapi key", "  apis:\n    - name: gateway\n      backstage: gateway\n      pathPrefix: /x\n", nil, "pathPrefix does not apply"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := writeProject(t, tc.contracts, tc.files)
			_, err := Validate(context.Background(), cfg, nil)
			var invalid *InvalidError
			if !errors.As(err, &invalid) {
				t.Fatalf("Validate error = %v, want an InvalidError", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func TestValidate_ValidPack_HasNoFindingAndNoWarning(t *testing.T) {
	cfg, _ := writeProject(t, baseContracts, map[string]string{
		"wiremock/mappings/gateway.json": validGraphQLStub,
		"wiremock/mappings/rest.json":    validRESTStub,
		"payloads/submitted.json":        legacyPayload,
	})
	scenarios := []ScenarioFile{{
		Path:     filepath.Join("scenarios", "s.yaml"),
		Scenario: publishScenario("Journal.Article", "submitted.json", nil, map[string]any{"articleId": "7", "spaceId": "s"}),
	}}

	r, err := Validate(context.Background(), cfg, scenarios)
	if err != nil {
		t.Fatalf("Validate returned error: %v", err)
	}
	if len(r.Findings) != 0 || len(r.Warnings) != 0 {
		t.Errorf("findings = %v, warnings = %v, want none", findingStrings(r), warningStrings(r))
	}
	if r.Failed() {
		t.Error("Failed() = true for a clean result")
	}
}

// TestValidate_StubBreaksTheContract_ReportsTheFinding holds the finding format
// of section 6 and the stub rules of sections 6.1 and 6.3.
func TestValidate_StubBreaksTheContract_ReportsTheFinding(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			"graphql jsonBody",
			map[string]string{"wiremock/mappings/a.json": `{"request": {"urlPath": "/graphql"}, "response": {"jsonBody": {"data": {"article": {"headline": "x"}}}}}`},
			"wiremock/mappings/a.json $.response.jsonBody.data.article.headline: field is absent from type Article. An alias is not supported. (contract gateway)",
		},
		{
			"graphql body string",
			map[string]string{"wiremock/mappings/a.json": `{"request": {"url": "/graphql?x=1"}, "response": {"body": "{\"data\": {\"article\": {\"title\": null}}}"}}`},
			"wiremock/mappings/a.json $.response.body.data.article.title: null value for the non-null type String! (contract gateway)",
		},
		{
			"graphql bodyFileName",
			map[string]string{
				"wiremock/mappings/a.json":      `{"request": {"urlPath": "/graphql"}, "response": {"bodyFileName": "article.json"}}`,
				"wiremock/__files/article.json": `{"data": {"article": {"wordCount": "many"}}}`,
			},
			"wiremock/__files/article.json $.data.article.wordCount: value many is not an Int within 32 bits (contract gateway)",
		},
		{
			"mapping inside a wrapper",
			map[string]string{"wiremock/mappings/a.json": `{"mappings": [` + validRESTStub + `, {"request": {"method": "GET", "urlPath": "/configs/7"}, "response": {"status": 500}}]}`},
			"wiremock/mappings/a.json $.mappings[1].response.status: status 500 is not a declared response of GET /configs/{id}, and the operation declares no default (contract journal)",
		},
		{
			"rest body",
			map[string]string{"wiremock/mappings/a.json": `{"request": {"method": "GET", "urlPathTemplate": "/configs/{id}"}, "response": {"jsonBody": {"id": "x", "name": "n"}}}`},
			"wiremock/mappings/a.json $.response.jsonBody.id: value must be an integer (contract journal)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := writeProject(t, baseContracts, tc.files)
			r, err := Validate(context.Background(), cfg, nil)
			if err != nil {
				t.Fatalf("Validate returned error: %v", err)
			}
			got := findingStrings(r)
			if len(got) != 1 || got[0] != tc.want {
				t.Errorf("findings = %q\nwant [%q]", got, tc.want)
			}
			if !r.Failed() {
				t.Error("Failed() = false with a finding")
			}
		})
	}
}

func TestValidate_ContractNone_SkipsTheStub(t *testing.T) {
	cfg, _ := writeProject(t, baseContracts, map[string]string{
		"wiremock/mappings/a.json": `{"request": {"urlPath": "/graphql"}, "response": {"jsonBody": {"data": {"aliased": 1}}}, "metadata": {"citadel": {"contract": "none"}}}`,
		"wiremock/mappings/b.json": `{"request": {"urlPath": "/elsewhere"}, "metadata": {"citadel": {"contract": "none"}}}`,
	})
	r, err := Validate(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Findings) != 0 || len(r.Warnings) != 0 {
		t.Errorf("findings = %v, warnings = %v, want none", findingStrings(r), warningStrings(r))
	}
}

// TestValidate_RESTStubSelection_FollowsSection63 holds rules 1 and 3 of
// section 6.3 and the coverage rule of section 6.4.
func TestValidate_RESTStubSelection_FollowsSection63(t *testing.T) {
	twoContracts := baseContracts + "    - name: journal-copy\n      backstage: journal-copy\n"
	journal, err := os.ReadFile("testdata/journal-api.yaml")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name         string
		contracts    string
		stub         string
		wantFinding  string
		wantWarning  string
		wantNoResult bool
	}{
		{
			name:        "two contracts match",
			contracts:   twoContracts,
			stub:        validRESTStub,
			wantFinding: "set metadata.citadel.contract",
		},
		{
			name:         "the override selects one contract",
			contracts:    twoContracts,
			stub:         `{"request": {"method": "GET", "urlPath": "/configs/7"}, "response": {"jsonBody": {"id": 7, "name": "n"}}, "metadata": {"citadel": {"contract": "journal-copy"}}}`,
			wantNoResult: true,
		},
		{
			name:        "the override names no openapi contract",
			contracts:   baseContracts,
			stub:        `{"request": {"method": "GET", "urlPath": "/configs/7"}, "metadata": {"citadel": {"contract": "events"}}}`,
			wantFinding: "not an openapi contract",
		},
		{
			name:        "the override names a contract with no matching path",
			contracts:   baseContracts,
			stub:        `{"request": {"method": "GET", "urlPath": "/nothing"}, "metadata": {"citadel": {"contract": "journal"}}}`,
			wantFinding: "matches no path of the contract",
		},
		{
			name:        "no contract covers the stub",
			contracts:   baseContracts,
			stub:        `{"request": {"method": "GET", "urlPath": "/unknown"}}`,
			wantWarning: "no contract covers GET /unknown",
		},
		{
			name:        "a pattern without an override",
			contracts:   baseContracts,
			stub:        `{"request": {"method": "GET", "urlPathPattern": "/configs/[0-9]+"}}`,
			wantWarning: "needs metadata.citadel.contract",
		},
		{
			name:        "a pattern with an override",
			contracts:   baseContracts,
			stub:        `{"request": {"method": "GET", "urlPathPattern": "/configs/[0-9]+"}, "response": {"status": 500}, "metadata": {"citadel": {"contract": "journal"}}}`,
			wantFinding: "status 500",
		},
		{
			name:        "any method",
			contracts:   baseContracts,
			stub:        `{"request": {"method": "ANY", "urlPath": "/configs/7"}}`,
			wantWarning: "any method",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := writeProject(t, tc.contracts, map[string]string{
				"contracts/journal-copy.yaml": string(journal),
				"wiremock/mappings/a.json":    tc.stub,
			})
			if !strings.Contains(tc.contracts, "journal-copy") {
				if err := os.Remove(filepath.Join(filepath.Dir(cfg.ContractsDir()), "contracts", "journal-copy.yaml")); err != nil {
					t.Fatal(err)
				}
			}
			r, err := Validate(context.Background(), cfg, nil)
			if err != nil {
				t.Fatalf("Validate returned error: %v", err)
			}
			findings, warnings := findingStrings(r), warningStrings(r)
			switch {
			case tc.wantNoResult:
				if len(findings) != 0 || len(warnings) != 0 {
					t.Errorf("findings = %v, warnings = %v, want none", findings, warnings)
				}
			case tc.wantFinding != "":
				if len(findings) != 1 || !strings.Contains(findings[0], tc.wantFinding) {
					t.Errorf("findings = %v, want one with %q", findings, tc.wantFinding)
				}
			default:
				if len(warnings) != 1 || !strings.Contains(warnings[0], tc.wantWarning) || len(findings) != 0 {
					t.Errorf("findings = %v, warnings = %v, want one warning with %q", findings, warnings, tc.wantWarning)
				}
			}
		})
	}
}

// TestValidate_StrictWithAWarning_Fails holds the strict rule of section 6.4.
func TestValidate_StrictWithAWarning_Fails(t *testing.T) {
	for _, strict := range []bool{false, true} {
		contracts := baseContracts
		if strict {
			contracts = "  strict: true\n" + contracts
		}
		cfg, _ := writeProject(t, contracts, map[string]string{
			"wiremock/mappings/a.json": `{"request": {"method": "GET", "urlPath": "/unknown"}}`,
		})
		r, err := Validate(context.Background(), cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Warnings) != 1 {
			t.Fatalf("warnings = %v, want one", warningStrings(r))
		}
		if r.Failed() != strict {
			t.Errorf("strict = %v: Failed() = %v", strict, r.Failed())
		}
	}
}

// TestValidate_PayloadBreaksTheContract_ReportsTheFinding holds section 6.2 for
// both payload forms.
func TestValidate_PayloadBreaksTheContract_ReportsTheFinding(t *testing.T) {
	cfg, dir := writeProject(t, baseContracts, map[string]string{
		"payloads/submitted.json": legacyPayload,
	})
	vars := map[string]any{"articleId": "7", "spaceId": ""}
	scenarioPath := filepath.Join(dir, "scenarios", "s.yaml")
	scenarios := []ScenarioFile{
		{Path: scenarioPath, Scenario: publishScenario("Journal.Article", "submitted.json", nil, vars)},
		{Path: scenarioPath, Scenario: publishScenario("Journal.Article", "", map[string]any{
			"type": "Article-Submitted",
			"data": map[string]any{"articleId": "{{ .articleId }}", "spaceId": "s"},
		}, vars)},
		{Path: scenarioPath, Scenario: publishScenario("Journal.Unknown", "", map[string]any{"type": "X"}, vars)},
	}

	r, err := Validate(context.Background(), cfg, scenarios)
	if err != nil {
		t.Fatalf("Validate returned error: %v", err)
	}
	wantFindings := []string{
		"payloads/submitted.json $.data.spaceId: minLength: got 0, want 1 (contract events)",
		"scenarios/s.yaml $.steps[0].data.data.articleId: got string, want integer (contract events)",
	}
	if got := findingStrings(r); strings.Join(got, "\n") != strings.Join(wantFindings, "\n") {
		t.Errorf("findings =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantFindings, "\n"))
	}
	if got := warningStrings(r); len(got) != 1 || !strings.Contains(got[0], "no contract lists exchange Journal.Unknown") {
		t.Errorf("warnings = %v, want one about Journal.Unknown", got)
	}
}
