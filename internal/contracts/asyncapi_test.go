package contracts

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// asyncContract loads an AsyncAPI fixture with the given payload scope.
func asyncContract(t *testing.T, name, file, scope string) *asyncAPIContract {
	t.Helper()
	data, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	c, err := loadAsyncAPIContract(name, data, scope)
	if err != nil {
		t.Fatalf("load %s: %v", file, err)
	}
	return c
}

func TestLoadAsyncAPIContract_VersionThree_IsUnsupported(t *testing.T) {
	_, err := loadAsyncAPIContract("events", []byte("asyncapi: 3.0.0\nchannels: {}\n"), ScopeAuto)
	var invalid *InvalidError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), "unsupported AsyncAPI version") {
		t.Fatalf("error = %v, want an InvalidError about the version", err)
	}
}

// TestCheckEvent_ValidPayload_PassesEveryLookupForm holds the message lookup
// and the scope rules of docs/contracts-design.md section 6.2 on payloads that
// match.
func TestCheckEvent_ValidPayload_PassesEveryLookupForm(t *testing.T) {
	cases := []struct {
		name     string
		scope    string
		exchange string
		payload  string
	}{
		{"envelope channel with auto scope", ScopeAuto, "public.journal.Article.v1",
			`{"specversion": "1.0", "type": "Article.Published", "id": "1", "time": "2026-12-02T10:00:00Z", "data": {"articleId": 7}}`},
		{"legacy channel with auto scope", ScopeAuto, "Journal.Article",
			`{"type": "Article-Submitted", "data": {"articleId": 7, "spaceId": "s"}}`},
		{"message found by messageId", ScopeAuto, "Journal.Article",
			`{"type": "Article-Withdrawn", "data": {"articleId": 7}}`},
		{"message found by title", ScopeAuto, "Journal.Task",
			`{"type": "Task-Assigned", "data": {"assignee": "editor"}}`},
		{"single message channel", ScopeAuto, "Journal.Single",
			`{"type": "Not-The-Name", "data": {"id": "1"}}`},
		{"data scope", ScopeData, "Journal.Article",
			`{"type": "Article-Submitted", "data": {"articleId": 7, "spaceId": "s"}}`},
		{"envelope scope", ScopeEnvelope, "Journal.Single",
			`{"type": "Something-Else", "id": "1"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := asyncContract(t, "events", "events.yaml", tc.scope)
			results, covered := checkEvent([]*asyncAPIContract{c}, tc.exchange, decodeTestJSON(t, tc.payload), nil)
			if !covered {
				t.Fatal("covered = false, want true")
			}
			if len(results) != 0 {
				t.Errorf("results = %v, want none", results)
			}
		})
	}
}

// TestCheckEvent_BrokenRule_ReportsTheIssue holds one failing case for each
// rule of section 6.2.
func TestCheckEvent_BrokenRule_ReportsTheIssue(t *testing.T) {
	cases := []struct {
		name     string
		scope    string
		exchange string
		payload  string
		wantPath string
		wantRule string
	}{
		{"envelope member type", ScopeAuto, "public.journal.Article.v1",
			`{"specversion": "1.0", "type": "Article.Published", "id": "1", "data": {"articleId": "7"}}`,
			"$.data.articleId", "want integer"},
		{"envelope format", ScopeAuto, "public.journal.Article.v1",
			`{"specversion": "1.0", "type": "Article.Published", "id": "1", "time": "yesterday", "data": {"articleId": 7}}`,
			"$.time", "date-time"},
		{"legacy data member", ScopeAuto, "Journal.Article",
			`{"type": "Article-Submitted", "data": {"articleId": 7, "spaceId": ""}}`,
			"$.data.spaceId", "minLength"},
		{"legacy payload with no data member", ScopeAuto, "Journal.Article",
			`{"type": "Article-Submitted"}`,
			"$.data", "no data member"},
		{"type that is not a message of the channel", ScopeAuto, "Journal.Article",
			`{"type": "Article-Deleted", "data": {}}`,
			"$.type", "is not a message of channel Journal.Article"},
		{"envelope scope on a data schema", ScopeEnvelope, "Journal.Article",
			`{"type": "Article-Submitted", "data": {"articleId": 7, "spaceId": "s"}}`,
			"$", "missing properties"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := asyncContract(t, "events", "events.yaml", tc.scope)
			results, covered := checkEvent([]*asyncAPIContract{c}, tc.exchange, decodeTestJSON(t, tc.payload), nil)
			if !covered {
				t.Fatal("covered = false, want true")
			}
			if len(results) != 1 {
				t.Fatalf("results = %v, want exactly one", results)
			}
			if results[0].Path != tc.wantPath || !strings.Contains(results[0].Rule, tc.wantRule) {
				t.Errorf("result = %+v, want path %q and a rule with %q", results[0], tc.wantPath, tc.wantRule)
			}
			if results[0].Contract != "events" {
				t.Errorf("contract = %q, want events", results[0].Contract)
			}
		})
	}
}

func TestCheckEvent_UnknownExchange_IsNotCovered(t *testing.T) {
	c := asyncContract(t, "events", "events.yaml", ScopeAuto)
	results, covered := checkEvent([]*asyncAPIContract{c}, "Journal.Unknown", decodeTestJSON(t, `{"type": "X"}`), nil)
	if covered || len(results) != 0 {
		t.Errorf("covered = %v, results = %v, want an uncovered payload with no result", covered, results)
	}
}

// TestCheckEvent_TwoContractsListTheMessage_PassesWhenOneAccepts holds rule 5
// of section 6.2 for a legacy exchange that two publishers list.
func TestCheckEvent_TwoContractsListTheMessage_PassesWhenOneAccepts(t *testing.T) {
	first := asyncContract(t, "events", "events.yaml", ScopeAuto)
	second := asyncContract(t, "other", "events-other.json", ScopeAuto)
	both := []*asyncAPIContract{first, second}

	accepted := decodeTestJSON(t, `{"type": "Article-Submitted", "data": {"articleId": "7"}}`)
	if results, _ := checkEvent(both, "Journal.Article", accepted, nil); len(results) != 0 {
		t.Errorf("results = %v, want none, because the second contract accepts the payload", results)
	}

	rejected := decodeTestJSON(t, `{"type": "Article-Submitted", "data": {"articleId": true, "spaceId": "s"}}`)
	results, _ := checkEvent(both, "Journal.Article", rejected, nil)
	seen := map[string]bool{}
	for _, r := range results {
		seen[r.Contract] = true
	}
	if !seen["events"] || !seen["other"] {
		t.Errorf("results = %v, want the result of every candidate", results)
	}
}

// TestCheckEvent_PlaceholderValue_SkipsTheValueRules holds rule 1 of section
// 6.2: a value that has no value at validation time is not judged.
func TestCheckEvent_PlaceholderValue_SkipsTheValueRules(t *testing.T) {
	c := asyncContract(t, "events", "events.yaml", ScopeAuto)
	payload := decodeTestJSON(t, `{"type": "Article-Submitted", "data": {"articleId": "__citadel_placeholder__", "spaceId": "s"}}`)

	results, _ := checkEvent([]*asyncAPIContract{c}, "Journal.Article", payload, map[string]bool{"$.data.articleId": true})
	if len(results) != 0 {
		t.Errorf("results = %v, want none for a placeholder value", results)
	}
}
