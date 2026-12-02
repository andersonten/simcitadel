package contracts

import (
	"context"
	"os"
	"strings"
	"testing"
)

// openContract loads an OpenAPI fixture with the given path prefix.
func openContract(t *testing.T, name, file, prefix string) *openAPIContract {
	t.Helper()
	data, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	c, err := loadOpenAPIContract(context.Background(), name, data, prefix)
	if err != nil {
		t.Fatalf("load %s: %v", file, err)
	}
	return c
}

// TestOpenAPIMatch_StubPath_SelectsTheTemplate holds rule 2 of section 6.3 of
// docs/contracts-design.md.
func TestOpenAPIMatch_StubPath_SelectsTheTemplate(t *testing.T) {
	cases := []struct {
		name     string
		prefix   string
		route    stubRoute
		wantPath string
	}{
		{"a literal wins over a template", "", stubRoute{method: "GET", path: "/configs/current"}, "/configs/current"},
		{"a template segment matches one segment", "", stubRoute{method: "GET", path: "/configs/7"}, "/configs/{id}"},
		{"a urlPathTemplate segment matches a template segment", "", stubRoute{method: "GET", path: "/configs/{configId}", template: true}, "/configs/{id}"},
		{"the prefix is removed", "/journal", stubRoute{method: "GET", path: "/journal/configs/7"}, "/configs/{id}"},
		{"another prefix does not match", "/journal", stubRoute{method: "GET", path: "/other/configs/7"}, ""},
		{"a longer path does not match", "", stubRoute{method: "GET", path: "/configs/7/history"}, ""},
		{"a pattern matches a sample path", "", stubRoute{method: "GET", pattern: "/configs/[0-9]+"}, "/configs/{id}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := openContract(t, "journal", "journal-api.yaml", tc.prefix)
			got := c.match(tc.route)
			gotPath := ""
			if got != nil {
				gotPath = got.raw
			}
			if gotPath != tc.wantPath {
				t.Errorf("match = %q, want %q", gotPath, tc.wantPath)
			}
		})
	}
}

func TestOpenAPICheckResponse_ValidStub_HasNoIssue(t *testing.T) {
	cases := []struct {
		name   string
		route  stubRoute
		status int
		body   string
	}{
		{"declared status and body", stubRoute{method: "GET", path: "/configs/7"}, 200, `{"id": 7, "name": "n"}`},
		{"declared status with no JSON body", stubRoute{method: "GET", path: "/configs/7"}, 404, ""},
		{"default response", stubRoute{method: "POST", path: "/configs"}, 201, `{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := openContract(t, "journal", "journal-api.yaml", "")
			var body any
			if tc.body != "" {
				body = decodeTestJSON(t, tc.body)
			}
			if issues := c.checkResponse(c.match(tc.route), tc.route.method, tc.status, body, tc.body != ""); len(issues) != 0 {
				t.Errorf("issues = %v, want none", issues)
			}
		})
	}
}

// TestOpenAPICheckResponse_BrokenRule_ReportsTheIssue holds rules 4 and 5 of
// section 6.3.
func TestOpenAPICheckResponse_BrokenRule_ReportsTheIssue(t *testing.T) {
	cases := []struct {
		name     string
		route    stubRoute
		status   int
		body     string
		wantPath string
		wantRule string
	}{
		{"undeclared method", stubRoute{method: "DELETE", path: "/configs/7"}, 204, "", "$.request.method", "operation DELETE /configs/{id} is absent"},
		{"undeclared status", stubRoute{method: "GET", path: "/configs/7"}, 500, "", "$.response.status", "status 500 is not a declared response of GET /configs/{id}"},
		{"body member type", stubRoute{method: "GET", path: "/configs/7"}, 200, `{"id": "7", "name": "n"}`, "$.id", "integer"},
		{"body missing member", stubRoute{method: "GET", path: "/configs/current"}, 200, `{"id": 7}`, "$.name", "is missing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := openContract(t, "journal", "journal-api.yaml", "")
			var body any
			if tc.body != "" {
				body = decodeTestJSON(t, tc.body)
			}
			issues := c.checkResponse(c.match(tc.route), tc.route.method, tc.status, body, tc.body != "")
			if len(issues) != 1 {
				t.Fatalf("issues = %v, want exactly one", issues)
			}
			if issues[0].Path != tc.wantPath || !strings.Contains(issues[0].Rule, tc.wantRule) {
				t.Errorf("issue = %+v, want path %q and a rule with %q", issues[0], tc.wantPath, tc.wantRule)
			}
		})
	}
}

// TestLoadOpenAPIContract_Swagger2_ConvertsBeforeTheCheck holds the last
// sentence of section 6.3.
func TestLoadOpenAPIContract_Swagger2_ConvertsBeforeTheCheck(t *testing.T) {
	c := openContract(t, "legacy", "legacy-api.json", "/v1")
	route := stubRoute{method: "GET", path: "/v1/articles/12"}
	tmpl := c.match(route)
	if tmpl == nil || tmpl.raw != "/articles/{articleId}" {
		t.Fatalf("match = %v, want /articles/{articleId}", tmpl)
	}

	if issues := c.checkResponse(tmpl, "GET", 200, decodeTestJSON(t, `{"id": 12, "title": "t"}`), true); len(issues) != 0 {
		t.Errorf("issues for a valid body = %v, want none", issues)
	}
	issues := c.checkResponse(tmpl, "GET", 200, decodeTestJSON(t, `{"id": 12, "title": 3}`), true)
	if len(issues) != 1 || issues[0].Path != "$.title" {
		t.Errorf("issues = %v, want one at $.title", issues)
	}
}

func TestLoadOpenAPIContract_InvalidDocument_IsInvalidInput(t *testing.T) {
	if _, err := loadOpenAPIContract(context.Background(), "x", []byte("openapi: [unclosed"), ""); err == nil {
		t.Fatal("loadOpenAPIContract accepted a broken document")
	}
}
