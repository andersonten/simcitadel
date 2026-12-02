package contracts

import (
	"os"
	"strings"
	"testing"
)

// gatewaySchema loads the GraphQL fixture of docs/contracts-design.md section 8.
func gatewaySchema(t *testing.T) *graphQLContract {
	t.Helper()
	data, err := os.ReadFile("testdata/gateway.graphql")
	if err != nil {
		t.Fatal(err)
	}
	c, err := loadGraphQLContract("gateway", data)
	if err != nil {
		t.Fatalf("load the fixture schema: %v", err)
	}
	return c
}

func TestLoadGraphQLContract_InvalidSDL_IsInvalidInput(t *testing.T) {
	if _, err := loadGraphQLContract("gateway", []byte("type Query { a: Missing }")); err == nil {
		t.Fatal("loadGraphQLContract accepted an undefined type")
	}
}

func TestCheckGraphQLResponse_ValidBody_HasNoIssue(t *testing.T) {
	c := gatewaySchema(t)
	body := decodeTestJSON(t, `{
	  "data": {
	    "article": {
	      "__typename": "Article",
	      "id": 7,
	      "title": "A",
	      "status": "SUBMITTED",
	      "wordCount": 2147483647,
	      "score": 1.5,
	      "open": true,
	      "submittedAt": {"any": "shape"},
	      "authors": [{"id": "a1", "name": null}],
	      "related": [null, {"__typename": "Journal", "id": "j", "name": "J"}]
	    },
	    "node": {"__typename": "Author", "id": "a1", "name": "N"},
	    "search": [{"id": "x"}]
	  },
	  "errors": [{"message": "partial"}]
	}`)

	if issues := c.checkResponse(body); len(issues) != 0 {
		t.Errorf("issues = %v, want none", issues)
	}
}

func TestCheckGraphQLResponse_MutationField_HasNoIssue(t *testing.T) {
	c := gatewaySchema(t)
	body := decodeTestJSON(t, `{"data": {"submitArticle": {"id": "1"}}}`)
	if issues := c.checkResponse(body); len(issues) != 0 {
		t.Errorf("issues = %v, want none", issues)
	}
}

func TestCheckGraphQLResponse_ErrorsWithNullData_HasNoIssue(t *testing.T) {
	c := gatewaySchema(t)
	body := decodeTestJSON(t, `{"data": null, "errors": [{"message": "boom"}]}`)
	if issues := c.checkResponse(body); len(issues) != 0 {
		t.Errorf("issues = %v, want none", issues)
	}
}

// TestCheckGraphQLResponse_BrokenRule_ReportsOneIssue holds one failing case
// for each rule of docs/contracts-design.md section 6.1.
func TestCheckGraphQLResponse_BrokenRule_ReportsOneIssue(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantPath string
		wantRule string
	}{
		{"data is not an object", `{"data": []}`, "$.data", "not an object"},
		{"top level field absent", `{"data": {"articles": []}}`, "$.data.articles", "absent from types Query and Mutation"},
		{"field absent", `{"data": {"article": {"headline": "x"}}}`, "$.data.article.headline", "field is absent from type Article. An alias is not supported."},
		{"typename on object", `{"data": {"article": {"__typename": "Journal"}}}`, "$.data.article.__typename", "is not type Article"},
		{"typename on interface", `{"data": {"node": {"__typename": "Journal"}}}`, "$.data.node.__typename", "not a possible type of Node"},
		{"typename selects the type", `{"data": {"node": {"__typename": "Author", "title": "x"}}}`, "$.data.node.title", "absent from type Author"},
		{"abstract without typename", `{"data": {"node": {"id": "1", "title": "x"}}}`, "$.data.node.title", "absent from a possible type of Node"},
		{"union without typename", `{"data": {"search": [{"name": "x"}]}}`, "$.data.search[0].name", "absent from a possible type of SearchResult"},
		{"null on non-null", `{"data": {"article": {"title": null}}}`, "$.data.article.title", "null value for the non-null type String!"},
		{"null element on non-null list", `{"data": {"article": {"authors": [null]}}}`, "$.data.article.authors[0]", "non-null type Author!"},
		{"list is not an array", `{"data": {"article": {"authors": {}}}}`, "$.data.article.authors", "not a list"},
		{"object is not an object", `{"data": {"article": "x"}}`, "$.data.article", "not an object"},
		{"Int above 32 bits", `{"data": {"article": {"wordCount": 2147483648}}}`, "$.data.article.wordCount", "Int"},
		{"Int with a fraction", `{"data": {"article": {"wordCount": 1.5}}}`, "$.data.article.wordCount", "Int"},
		{"Float as a string", `{"data": {"article": {"score": "1.5"}}}`, "$.data.article.score", "Float"},
		{"String as a number", `{"data": {"article": {"title": 1}}}`, "$.data.article.title", "String"},
		{"Boolean as a string", `{"data": {"article": {"open": "true"}}}`, "$.data.article.open", "Boolean"},
		{"ID as a boolean", `{"data": {"article": {"id": true}}}`, "$.data.article.id", "ID"},
		{"ID as a fraction", `{"data": {"article": {"id": 1.5}}}`, "$.data.article.id", "ID"},
		{"enum value", `{"data": {"article": {"status": "PUBLISHED"}}}`, "$.data.article.status", "enum ArticleStatus"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := gatewaySchema(t)
			issues := c.checkResponse(decodeTestJSON(t, tc.body))
			if len(issues) != 1 {
				t.Fatalf("issues = %v, want exactly one", issues)
			}
			if issues[0].Path != tc.wantPath {
				t.Errorf("path = %q, want %q", issues[0].Path, tc.wantPath)
			}
			if !strings.Contains(issues[0].Rule, tc.wantRule) {
				t.Errorf("rule = %q, want it to contain %q", issues[0].Rule, tc.wantRule)
			}
		})
	}
}
