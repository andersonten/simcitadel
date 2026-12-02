package contracts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/andersonten/simcitadel/internal/config"
)

const testBackstageToken = "test-token"

// entity is one Backstage catalog answer of the fake server.
type entity struct {
	status int
	typ    string
	def    string
	etag   string
}

// backstageServer starts a fake Backstage catalog. It answers the by-name
// route for the entities it holds and records each request path.
func backstageServer(t *testing.T, entities map[string]entity) (*httptest.Server, *[]string) {
	t.Helper()
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Method != http.MethodGet {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+testBackstageToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		e, ok := entities[strings.TrimPrefix(r.URL.Path, "/api/catalog/entities/by-name/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if e.status != 0 {
			http.Error(w, "upstream failure", e.status)
			return
		}
		body := map[string]any{
			"metadata": map[string]any{"etag": e.etag},
			"spec":     map[string]any{"type": e.typ, "definition": e.def},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &paths
}

// gatewayServer starts a fake GraphQL gateway that answers the introspection
// query with the fixture. The second answer lists the types in reverse order.
func gatewayServer(t *testing.T) (*httptest.Server, *[]*http.Request) {
	t.Helper()
	fixture, err := os.ReadFile(filepath.Join("testdata", "introspection.json"))
	if err != nil {
		t.Fatal(err)
	}
	var requests []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		requests = append(requests, r)
		if r.Method != http.MethodPost || !strings.Contains(string(body), "__schema") {
			http.Error(w, "not an introspection query", http.StatusBadRequest)
			return
		}
		answer := fixture
		if len(requests)%2 == 0 {
			answer = reversedTypes(t, fixture)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(answer)
	}))
	t.Cleanup(srv.Close)
	return srv, &requests
}

// reversedTypes returns the introspection fixture with the types in reverse
// order.
func reversedTypes(t *testing.T, fixture []byte) []byte {
	t.Helper()
	var doc map[string]map[string]map[string]any
	if err := json.Unmarshal(fixture, &doc); err != nil {
		t.Fatal(err)
	}
	types := doc["data"]["__schema"]["types"].([]any)
	for i, j := 0, len(types)-1; i < j; i, j = i+1, j-1 {
		types[i], types[j] = types[j], types[i]
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// fixture returns the content of a file in testdata.
func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// backstageBlock returns a contracts block that reads from a Backstage server.
func backstageBlock(url, apis string) string {
	return "  backstage:\n    url: " + url + "\n    token: \"${CITADEL_TEST_BACKSTAGE_TOKEN}\"\n  apis:\n" + apis
}

// readLock reads the lock file of a project.
func readLock(t *testing.T, dir string) []LockRecord {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "contracts", "contracts.lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	var lock struct {
		Contracts []LockRecord `json:"contracts"`
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		t.Fatalf("decode lock: %v\n%s", err, data)
	}
	return lock.Contracts
}

// listDir returns the sorted names of the files in a directory.
func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

// mustLoad loads a config file.
func mustLoad(t *testing.T, path string) *config.CitadelConfig {
	t.Helper()
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	return cfg
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestPull_BackstageSources_WritesEachFormatAndTheLock(t *testing.T) {
	t.Setenv("CITADEL_TEST_BACKSTAGE_TOKEN", testBackstageToken)
	openapiJSON := fixture(t, "legacy-api.json")
	srv, paths := backstageServer(t, map[string]entity{
		"api/default/journal": {typ: TypeOpenAPI, def: openapiJSON, etag: "e-journal"},
		"api/default/events":  {typ: TypeAsyncAPI, def: fixture(t, "events.yaml"), etag: "e-events"},
		"api/team-a/subgraph": {typ: TypeGraphQL, def: fixture(t, "gateway.graphql"), etag: "e-subgraph"},
	})
	dir := t.TempDir()
	cfg := loadConfig(t, dir, backstageBlock(srv.URL, `    - name: journal
      backstage: journal
    - name: events
      backstage: api:events
    - name: subgraph
      backstage: team-a/subgraph
`))

	records, err := Pull(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}

	want := []string{"contracts.lock.json", "events.yaml", "journal.json", "subgraph.graphql"}
	if got := listDir(t, filepath.Join(dir, "contracts")); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("files = %v, want %v", got, want)
	}
	written, err := os.ReadFile(filepath.Join(dir, "contracts", "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(written) != openapiJSON {
		t.Error("journal.json does not hold the definition as Backstage returns it")
	}
	sort.Strings(*paths)
	wantPaths := []string{
		"/api/catalog/entities/by-name/api/default/events",
		"/api/catalog/entities/by-name/api/default/journal",
		"/api/catalog/entities/by-name/api/team-a/subgraph",
	}
	if strings.Join(*paths, ",") != strings.Join(wantPaths, ",") {
		t.Errorf("request paths = %v, want %v", *paths, wantPaths)
	}

	lock := readLock(t, dir)
	if len(lock) != 3 || len(records) != 3 {
		t.Fatalf("lock = %+v, records = %+v, want 3 of each", lock, records)
	}
	wantLock := []LockRecord{
		{Name: "events", Type: TypeAsyncAPI, Source: "backstage:api:default/events", Etag: "e-events"},
		{Name: "journal", Type: TypeOpenAPI, Source: "backstage:api:default/journal", Etag: "e-journal", SHA256: sha256Hex(written)},
		{Name: "subgraph", Type: TypeGraphQL, Source: "backstage:api:team-a/subgraph", Etag: "e-subgraph"},
	}
	for i, w := range wantLock {
		got := lock[i]
		if got.Name != w.Name || got.Type != w.Type || got.Source != w.Source || got.Etag != w.Etag {
			t.Errorf("lock[%d] = %+v, want %+v", i, got, w)
		}
		if w.SHA256 != "" && got.SHA256 != w.SHA256 {
			t.Errorf("lock[%d].sha256 = %s, want %s", i, got.SHA256, w.SHA256)
		}
		if got.FetchedAt == "" {
			t.Errorf("lock[%d] has no fetchedAt", i)
		}
	}

	if _, err := Validate(context.Background(), cfg, nil); err != nil {
		t.Errorf("Validate after Pull: %v", err)
	}
}

func TestPull_IntrospectSource_WritesSortedSDL(t *testing.T) {
	t.Setenv("CITADEL_TEST_GATEWAY_TOKEN", "gw-token")
	srv, requests := gatewayServer(t)
	t.Setenv("CITADEL_TEST_GATEWAY_URL", srv.URL+"/graphql")
	dir := t.TempDir()
	cfg := loadConfig(t, dir, `  apis:
    - name: gateway
      introspect:
        url: "${CITADEL_TEST_GATEWAY_URL}"
        headers:
          Authorization: "Bearer ${CITADEL_TEST_GATEWAY_TOKEN}"
`)

	records, err := Pull(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	path := filepath.Join(dir, "contracts", "gateway.graphql")
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Pull(context.Background(), cfg, nil); err != nil {
		t.Fatalf("second Pull: %v", err)
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if string(first) != string(second) {
		t.Errorf("a different type order gives a different file:\n%s\n---\n%s", first, second)
	}
	r := (*requests)[0]
	if r.URL.Path != "/graphql" || r.Header.Get("Authorization") != "Bearer gw-token" || r.Header.Get("Content-Type") != "application/json" {
		t.Errorf("request = %s %s, Authorization %q, Content-Type %q", r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"))
	}
	if records[0].Source != "introspect:${CITADEL_TEST_GATEWAY_URL}" || records[0].Type != TypeGraphQL || records[0].Etag != "" {
		t.Errorf("record = %+v", records[0])
	}
	sdl := string(first)
	for _, want := range []string{
		"type Article implements Node",
		`headline: String @deprecated(reason: "Use title.")`,
		"LEGACY @deprecated",
		`search(term: String = "all", first: Int = 10): [SearchResult!]!`,
		"union SearchResult = Article | Journal",
		"input ArticleInput",
		"status: ArticleStatus = DRAFT",
		"scalar DateTime",
		"directive @cacheControl(maxAge: Int) on FIELD_DEFINITION | OBJECT",
		"Returns one article.",
	} {
		if !strings.Contains(sdl, want) {
			t.Errorf("SDL has no %q:\n%s", want, sdl)
		}
	}
	for _, absent := range []string{"__Schema", "scalar ID", "scalar String", "directive @include", "directive @deprecated"} {
		if strings.Contains(sdl, absent) {
			t.Errorf("SDL holds the built-in %q:\n%s", absent, sdl)
		}
	}
	if strings.Index(sdl, "type Article ") > strings.Index(sdl, "type Journal ") {
		t.Errorf("the definitions are not sorted:\n%s", sdl)
	}
	c, err := loadGraphQLContract("gateway", first)
	if err != nil {
		t.Fatalf("the SDL does not load: %v", err)
	}
	if issues := c.checkResponse(decodeTestJSON(t, `{"data": {"article": {"__typename": "Article", "id": "1", "title": "T"}}}`)); len(issues) != 0 {
		t.Errorf("issues = %+v", issues)
	}
}

func TestPull_FailedFetch_WritesNoFile(t *testing.T) {
	tests := []struct {
		name     string
		token    string
		entities map[string]entity
		closed   bool
		want     string
	}{
		{
			name:  "error status",
			token: testBackstageToken,
			entities: map[string]entity{
				"api/default/journal": {typ: TypeOpenAPI, def: fixture(t, "legacy-api.json")},
				"api/default/events":  {status: http.StatusInternalServerError},
			},
			want: "status 500",
		},
		{
			name:  "unknown entity",
			token: testBackstageToken,
			entities: map[string]entity{
				"api/default/journal": {typ: TypeOpenAPI, def: fixture(t, "legacy-api.json")},
			},
			want: "status 404",
		},
		{
			name:  "token rejected",
			token: "wrong-token",
			entities: map[string]entity{
				"api/default/journal": {typ: TypeOpenAPI, def: fixture(t, "legacy-api.json")},
				"api/default/events":  {typ: TypeAsyncAPI, def: fixture(t, "events.yaml")},
			},
			want: "rejects the token",
		},
		{
			name:   "no answer",
			token:  testBackstageToken,
			closed: true,
			want:   "request",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CITADEL_TEST_BACKSTAGE_TOKEN", tt.token)
			srv, _ := backstageServer(t, tt.entities)
			if tt.closed {
				srv.Close()
			}
			dir := t.TempDir()
			cfg := loadConfig(t, dir, backstageBlock(srv.URL, `    - name: journal
      backstage: journal
    - name: events
      backstage: events
`))
			old := filepath.Join(dir, "contracts", "journal.yaml")
			writeFile(t, old, "openapi: 3.0.3\n")

			_, err := Pull(context.Background(), cfg, nil)

			var se *SourceError
			if !errors.As(err, &se) {
				t.Fatalf("err = %v, want a SourceError", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %q, want it to contain %q", err, tt.want)
			}
			if got := listDir(t, filepath.Join(dir, "contracts")); strings.Join(got, ",") != "journal.yaml" {
				t.Errorf("files = %v, want only the old journal.yaml", got)
			}
			if data, _ := os.ReadFile(old); string(data) != "openapi: 3.0.3\n" {
				t.Errorf("journal.yaml changed to %q", data)
			}
		})
	}
}

func TestPull_IntrospectionErrors_IsSourceError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"errors": [{"message": "introspection is disabled"}]}`)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("CITADEL_TEST_GATEWAY_URL", srv.URL)
	dir := t.TempDir()
	cfg := loadConfig(t, dir, "  apis:\n    - name: gateway\n      introspect:\n        url: \"${CITADEL_TEST_GATEWAY_URL}\"\n")

	_, err := Pull(context.Background(), cfg, nil)

	var se *SourceError
	if !errors.As(err, &se) || !strings.Contains(err.Error(), "introspection is disabled") {
		t.Fatalf("err = %v, want a SourceError with the gateway error", err)
	}
	if got := listDir(t, filepath.Join(dir, "contracts")); len(got) != 0 {
		t.Errorf("files = %v, want none", got)
	}
}

func TestPull_UnusableEntity_IsInvalidInput(t *testing.T) {
	tests := []struct {
		name   string
		entity entity
		apis   string
		want   string
	}{
		{
			name:   "unsupported type",
			entity: entity{typ: "grpc", def: "syntax = \"proto3\";"},
			apis:   "    - name: journal\n      backstage: journal\n",
			want:   `unsupported type "grpc"`,
		},
		{
			name:   "key on the wrong type",
			entity: entity{typ: TypeAsyncAPI, def: fixture(t, "events.yaml")},
			apis:   "    - name: journal\n      backstage: journal\n      pathPrefix: /x\n",
			want:   "pathPrefix does not apply",
		},
		{
			name:   "no definition",
			entity: entity{typ: TypeOpenAPI},
			apis:   "    - name: journal\n      backstage: journal\n",
			want:   "no spec.definition",
		},
		{
			name:   "definition of another type",
			entity: entity{typ: TypeOpenAPI, def: fixture(t, "events.yaml")},
			apis:   "    - name: journal\n      backstage: journal\n",
			want:   "not an openapi document",
		},
		{
			name:   "definition that does not load",
			entity: entity{typ: TypeGraphQL, def: "type Query {"},
			apis:   "    - name: journal\n      backstage: journal\n",
			want:   `contract "journal"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CITADEL_TEST_BACKSTAGE_TOKEN", testBackstageToken)
			srv, _ := backstageServer(t, map[string]entity{"api/default/journal": tt.entity})
			dir := t.TempDir()
			cfg := loadConfig(t, dir, backstageBlock(srv.URL, tt.apis))

			_, err := Pull(context.Background(), cfg, nil)

			var ie *InvalidError
			if !errors.As(err, &ie) {
				t.Fatalf("err = %v, want an InvalidError", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %q, want it to contain %q", err, tt.want)
			}
			if got := listDir(t, filepath.Join(dir, "contracts")); len(got) != 0 {
				t.Errorf("files = %v, want none", got)
			}
		})
	}
}

func TestPull_ConfigError_IsInvalidInput(t *testing.T) {
	tests := []struct {
		name      string
		contracts string
		only      []string
		want      string
	}{
		{
			name:      "no contracts block",
			contracts: "",
			want:      "no contracts block",
		},
		{
			name:      "unknown only name",
			contracts: backstageBlock("http://backstage.invalid", "    - name: journal\n      backstage: journal\n"),
			only:      []string{"missing"},
			want:      `--only names "missing"`,
		},
		{
			name:      "no backstage block",
			contracts: "  apis:\n    - name: journal\n      backstage: journal\n",
			want:      "contracts.backstage.url",
		},
		{
			name:      "unset token variable",
			contracts: "  backstage:\n    url: http://backstage.invalid\n    token: \"${CITADEL_TEST_UNSET_TOKEN}\"\n  apis:\n    - name: journal\n      backstage: journal\n",
			want:      "CITADEL_TEST_UNSET_TOKEN",
		},
		{
			name:      "unset gateway variable",
			contracts: "  apis:\n    - name: gateway\n      introspect:\n        url: \"${CITADEL_TEST_UNSET_GATEWAY}\"\n",
			want:      "CITADEL_TEST_UNSET_GATEWAY",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CITADEL_TEST_BACKSTAGE_TOKEN", testBackstageToken)
			dir := t.TempDir()
			path := filepath.Join(dir, "citadel.yaml")
			body := "version: 1\nenvironment:\n  name: local\n"
			if tt.contracts != "" {
				body += "contracts:\n" + tt.contracts
			}
			writeFile(t, path, body)
			cfg := mustLoad(t, path)

			_, err := Pull(context.Background(), cfg, tt.only)

			var ie *InvalidError
			if !errors.As(err, &ie) {
				t.Fatalf("err = %v, want an InvalidError", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %q, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestPull_Only_PullsTheNamedEntryAndMergesTheLock(t *testing.T) {
	t.Setenv("CITADEL_TEST_BACKSTAGE_TOKEN", testBackstageToken)
	srv, paths := backstageServer(t, map[string]entity{
		"api/default/journal": {typ: TypeOpenAPI, def: fixture(t, "legacy-api.json"), etag: "new"},
	})
	dir := t.TempDir()
	cfg := loadConfig(t, dir, backstageBlock(srv.URL, `    - name: journal
      backstage: journal
    - name: events
      backstage: events
`))
	writeFile(t, filepath.Join(dir, "contracts", "contracts.lock.json"), `{"contracts": [
  {"name": "events", "type": "asyncapi", "source": "backstage:api:default/events", "etag": "kept", "sha256": "abc", "fetchedAt": "2026-01-01T00:00:00Z"},
  {"name": "removed", "type": "openapi", "source": "backstage:api:default/removed", "etag": "", "sha256": "def", "fetchedAt": "2026-01-01T00:00:00Z"}
]}`)

	if _, err := Pull(context.Background(), cfg, []string{"journal"}); err != nil {
		t.Fatalf("Pull: %v", err)
	}

	if len(*paths) != 1 {
		t.Errorf("requests = %v, want one for journal", *paths)
	}
	lock := readLock(t, dir)
	if len(lock) != 2 || lock[0].Name != "events" || lock[0].Etag != "kept" || lock[1].Name != "journal" || lock[1].Etag != "new" {
		t.Errorf("lock = %+v, want the kept events record and the new journal record", lock)
	}
}

func TestPull_UnchangedContent_KeepsFetchedAt(t *testing.T) {
	t.Setenv("CITADEL_TEST_BACKSTAGE_TOKEN", testBackstageToken)
	def := fixture(t, "legacy-api.json")
	srv, _ := backstageServer(t, map[string]entity{
		"api/default/journal": {typ: TypeOpenAPI, def: def, etag: "e2"},
	})
	dir := t.TempDir()
	cfg := loadConfig(t, dir, backstageBlock(srv.URL, "    - name: journal\n      backstage: journal\n"))
	writeFile(t, filepath.Join(dir, "contracts", "contracts.lock.json"), `{"contracts": [
  {"name": "journal", "type": "openapi", "source": "backstage:api:default/journal", "etag": "e1", "sha256": "`+sha256Hex([]byte(def))+`", "fetchedAt": "2026-01-01T00:00:00Z"}
]}`)

	if _, err := Pull(context.Background(), cfg, nil); err != nil {
		t.Fatalf("Pull: %v", err)
	}

	lock := readLock(t, dir)
	if len(lock) != 1 || lock[0].FetchedAt != "2026-01-01T00:00:00Z" || lock[0].Etag != "e2" {
		t.Errorf("lock = %+v, want the old fetchedAt and the new etag", lock)
	}
}

func TestPull_FormatChange_RemovesTheOldFile(t *testing.T) {
	t.Setenv("CITADEL_TEST_BACKSTAGE_TOKEN", testBackstageToken)
	srv, _ := backstageServer(t, map[string]entity{
		"api/default/journal": {typ: TypeOpenAPI, def: fixture(t, "legacy-api.json")},
	})
	dir := t.TempDir()
	cfg := loadConfig(t, dir, backstageBlock(srv.URL, "    - name: journal\n      backstage: journal\n"))
	writeFile(t, filepath.Join(dir, "contracts", "journal.yaml"), fixture(t, "journal-api.yaml"))
	writeFile(t, filepath.Join(dir, "contracts", "notes.txt"), "kept")

	if _, err := Pull(context.Background(), cfg, nil); err != nil {
		t.Fatalf("Pull: %v", err)
	}

	want := "contracts.lock.json,journal.json,notes.txt"
	if got := listDir(t, filepath.Join(dir, "contracts")); strings.Join(got, ",") != want {
		t.Errorf("files = %v, want %s", got, want)
	}
}
