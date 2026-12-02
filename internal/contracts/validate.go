package contracts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/andersonten/simcitadel/internal/config"
	"github.com/andersonten/simcitadel/internal/scenario"
)

// contractNone is the metadata.citadel.contract value that turns the contract
// check off for one stub.
const contractNone = "none"

// ScenarioFile is a parsed scenario and the file it came from.
type ScenarioFile struct {
	Path     string
	Scenario *scenario.Scenario
}

// Finding is one contract mismatch of docs/contracts-design.md section 6.
type Finding struct {
	File     string
	Path     string
	Rule     string
	Contract string
}

// String returns the finding in the format of section 6.
func (f Finding) String() string {
	return fmt.Sprintf("%s %s: %s (contract %s)", f.File, f.Path, f.Rule, f.Contract)
}

// Warning is one coverage warning of section 6.4: a stub or a payload that
// matches no contract.
type Warning struct {
	File    string
	Path    string
	Message string
}

// String returns the warning in the format of a finding, with no contract.
func (w Warning) String() string {
	return fmt.Sprintf("%s %s: %s", w.File, w.Path, w.Message)
}

// Result holds the findings and the coverage warnings of one validation.
type Result struct {
	Findings []Finding
	Warnings []Warning
	Strict   bool
}

// Failed reports whether the result is exit 2: a finding exists, or strict is
// true and a coverage warning exists.
func (r *Result) Failed() bool {
	return r != nil && (len(r.Findings) > 0 || (r.Strict && len(r.Warnings) > 0))
}

// contractSet holds the loaded contracts, by type.
type contractSet struct {
	graphql  []*graphQLContract
	stubPath map[string]string
	asyncapi []*asyncAPIContract
	openapi  []*openAPIContract
	types    map[string]string
}

// Validate runs every contract check of section 6 of docs/contracts-design.md
// against the WireMock pack and the event/publish steps of the scenarios. It
// reads only the contract directory, so it needs no network and no token. It
// returns nil when the configuration has no contracts block. A problem with the
// configuration or a contract file is an InvalidError.
func Validate(ctx context.Context, cfg *config.CitadelConfig, scenarios []ScenarioFile) (*Result, error) {
	settings, err := Resolve(cfg)
	if err != nil || settings == nil {
		return nil, err
	}
	set, err := loadContracts(ctx, settings)
	if err != nil {
		return nil, err
	}

	v := &validation{cfg: cfg, set: set, result: &Result{Strict: settings.Strict}}
	if err := v.checkStubs(ctx); err != nil {
		return nil, err
	}
	for _, sf := range scenarios {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v.checkScenario(sf)
	}
	v.result.sort()
	return v.result, nil
}

// loadContracts reads, types and loads the file of every configured entry.
func loadContracts(ctx context.Context, s *Settings) (*contractSet, error) {
	set := &contractSet{stubPath: map[string]string{}, types: map[string]string{}}
	for _, api := range s.APIs {
		path, err := contractFile(s.Dir, api.Name)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, invalidf("contract %q: read %s: %v", api.Name, path, err)
		}
		typ, err := sniffType(path, data)
		if err != nil {
			return nil, invalidf("contract %q: %s: %v", api.Name, path, err)
		}
		c, err := loadContract(ctx, api, typ, data)
		if err != nil {
			return nil, err
		}
		set.types[api.Name] = typ
		switch c := c.(type) {
		case *graphQLContract:
			set.graphql = append(set.graphql, c)
			set.stubPath[api.Name] = api.stubPath()
		case *asyncAPIContract:
			set.asyncapi = append(set.asyncapi, c)
		case *openAPIContract:
			set.openapi = append(set.openapi, c)
		}
	}
	return set, nil
}

// loadContract checks the keys of an entry against a type and loads the
// contract of that type.
func loadContract(ctx context.Context, api API, typ string, data []byte) (any, error) {
	if err := api.CheckType(typ); err != nil {
		return nil, err
	}
	switch typ {
	case TypeGraphQL:
		return loadGraphQLContract(api.Name, data)
	case TypeAsyncAPI:
		return loadAsyncAPIContract(api.Name, data, api.payloadScope())
	}
	return loadOpenAPIContract(ctx, api.Name, data, api.PathPrefix)
}

// contractExtensions are the file extensions that contracts pull writes.
var contractExtensions = []string{".graphql", ".yaml", ".json"}

// contractFile returns the one file of an entry in the contract directory.
func contractFile(dir, name string) (string, error) {
	var found []string
	for _, ext := range contractExtensions {
		path := filepath.Join(dir, name+ext)
		if _, err := os.Stat(path); err == nil {
			found = append(found, path)
		}
	}
	switch len(found) {
	case 0:
		return "", invalidf("contract %q has no file in %s; run citadel contracts pull", name, dir)
	case 1:
		return found[0], nil
	}
	return "", invalidf("contract %q has more than one file in %s: %s", name, dir, strings.Join(found, ", "))
}

// sniffType returns the contract type of a file from its extension and its
// top level keys.
func sniffType(path string, data []byte) (string, error) {
	if filepath.Ext(path) == ".graphql" {
		return TypeGraphQL, nil
	}
	doc, err := decodeDocument(data)
	if err != nil {
		return "", fmt.Errorf("parse the document: %w", err)
	}
	root, _ := doc.(map[string]any)
	switch {
	case root["asyncapi"] != nil:
		return TypeAsyncAPI, nil
	case root["openapi"] != nil, root["swagger"] != nil:
		return TypeOpenAPI, nil
	}
	return "", errors.New("the file is not an OpenAPI, AsyncAPI or GraphQL document")
}

// validation collects the result of one Validate call.
type validation struct {
	cfg    *config.CitadelConfig
	set    *contractSet
	result *Result
	seen   map[string]bool
}

// display returns a path relative to the config directory when it lies there.
func (v *validation) display(path string) string {
	if rel, err := filepath.Rel(v.cfg.BaseDir(), path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(path)
}

// addFinding records a finding once.
func (v *validation) addFinding(f Finding) {
	f.File = v.display(f.File)
	if v.once("f" + f.String()) {
		v.result.Findings = append(v.result.Findings, f)
	}
}

// addWarning records a coverage warning once.
func (v *validation) addWarning(w Warning) {
	w.File = v.display(w.File)
	if v.once("w" + w.String()) {
		v.result.Warnings = append(v.result.Warnings, w)
	}
}

// once reports whether key is new. A payload file that two scenarios publish
// gives the same finding twice, and the reader needs it once.
func (v *validation) once(key string) bool {
	if v.seen == nil {
		v.seen = map[string]bool{}
	}
	if v.seen[key] {
		return false
	}
	v.seen[key] = true
	return true
}

// checkStubs runs sections 6.1 and 6.3 on every mapping of the pack.
func (v *validation) checkStubs(ctx context.Context) error {
	dir := v.cfg.WireMockDir()
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil
	}
	stubs, err := readStubs(ctx, dir)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return &InvalidError{Msg: err.Error()}
	}
	for _, s := range stubs {
		if err := v.checkStub(s, dir); err != nil {
			return err
		}
	}
	return nil
}

// checkStub checks one mapping.
func (v *validation) checkStub(s stub, packDir string) error {
	override := s.doc.Metadata.Citadel.Contract
	if override == contractNone {
		return nil
	}
	route := s.route()
	if graphql := v.graphQLContractsFor(route, override); len(graphql) > 0 {
		return v.checkGraphQLStub(s, packDir, graphql)
	}
	return v.checkRESTStub(s, packDir, route, override)
}

// graphQLContractsFor returns the GraphQL contracts whose stubPath equals the
// request path of a route. An override narrows the list to one name.
func (v *validation) graphQLContractsFor(route stubRoute, override string) []*graphQLContract {
	if route.path == "" || route.template {
		return nil
	}
	var out []*graphQLContract
	for _, c := range v.set.graphql {
		if v.set.stubPath[c.name] == route.path && (override == "" || override == c.name) {
			out = append(out, c)
		}
	}
	return out
}

// checkGraphQLStub runs section 6.1 on a GraphQL stub.
func (v *validation) checkGraphQLStub(s stub, packDir string, candidates []*graphQLContract) error {
	if len(candidates) > 1 {
		v.addFinding(ambiguity(s, graphQLNames(candidates)))
		return nil
	}
	body, ok, err := s.body(packDir)
	if err != nil {
		return &InvalidError{Msg: err.Error()}
	}
	if !ok {
		return nil
	}
	for _, is := range candidates[0].checkResponse(body.value) {
		v.addFinding(Finding{File: body.file, Path: joinPath(body.path, is.Path), Rule: is.Rule, Contract: candidates[0].name})
	}
	return nil
}

// checkRESTStub runs section 6.3 on a stub that is not a GraphQL stub.
func (v *validation) checkRESTStub(s stub, packDir string, route stubRoute, override string) error {
	request := s.pointer + ".request"
	if override == "" && route.pattern != "" {
		v.addWarning(Warning{File: s.file, Path: request,
			Message: "a urlPattern or urlPathPattern stub needs metadata.citadel.contract to map to a contract"})
		return nil
	}
	if route.path == "" && route.pattern == "" {
		v.addWarning(Warning{File: s.file, Path: request, Message: "the stub has no request path, so no contract covers it"})
		return nil
	}
	if !httpMethods[route.method] {
		v.addWarning(Warning{File: s.file, Path: request,
			Message: fmt.Sprintf("the stub matches any method, so no operation is inferred for %s", routeText(route))})
		return nil
	}

	var contract *openAPIContract
	var tmpl *pathTemplate
	if override != "" {
		contract = v.openAPIContract(override)
		if contract == nil {
			v.addFinding(Finding{File: s.file, Path: s.pointer + ".metadata.citadel.contract", Contract: override,
				Rule: fmt.Sprintf("metadata.citadel.contract names %q, which is not an openapi contract", override)})
			return nil
		}
		if tmpl = contract.match(route); tmpl == nil {
			v.addFinding(Finding{File: s.file, Path: request, Contract: override,
				Rule: fmt.Sprintf("%s matches no path of the contract", routeText(route))})
			return nil
		}
	} else {
		var names []string
		for _, c := range v.set.openapi {
			if t := c.match(route); t != nil {
				contract, tmpl = c, t
				names = append(names, c.name)
			}
		}
		switch len(names) {
		case 0:
			v.addWarning(Warning{File: s.file, Path: request, Message: "no contract covers " + routeText(route)})
			return nil
		case 1:
		default:
			v.addFinding(ambiguity(s, names))
			return nil
		}
	}

	body, hasBody, err := s.body(packDir)
	if err != nil {
		return &InvalidError{Msg: err.Error()}
	}
	for _, is := range contract.checkResponse(tmpl, route.method, s.status(), body.value, hasBody) {
		f := Finding{File: s.file, Path: joinPath(s.pointer, is.Path), Rule: is.Rule, Contract: contract.name}
		if is.inBody {
			f.File, f.Path = body.file, joinPath(body.path, is.Path)
		}
		v.addFinding(f)
	}
	return nil
}

// openAPIContract returns the OpenAPI contract with the given name, or nil.
func (v *validation) openAPIContract(name string) *openAPIContract {
	for _, c := range v.set.openapi {
		if c.name == name {
			return c
		}
	}
	return nil
}

// ambiguity returns the finding for a stub that two or more contracts match.
func ambiguity(s stub, names []string) Finding {
	return Finding{
		File:     s.file,
		Path:     s.pointer + ".request",
		Contract: strings.Join(names, ", "),
		Rule:     "the stub matches more than one contract; set metadata.citadel.contract to one of " + strings.Join(names, ", "),
	}
}

// graphQLNames returns the names of GraphQL contracts.
func graphQLNames(contracts []*graphQLContract) []string {
	names := make([]string, len(contracts))
	for i, c := range contracts {
		names[i] = c.name
	}
	return names
}

// routeText returns the method and the path of a route for a message.
func routeText(route stubRoute) string {
	path := route.path
	if path == "" {
		path = route.pattern
	}
	method := route.method
	if method == "" {
		method = "ANY"
	}
	return method + " " + path
}

// checkScenario runs section 6.2 on every event/publish step of a scenario.
func (v *validation) checkScenario(sf ScenarioFile) {
	sc := sf.Scenario
	if sc == nil {
		return
	}
	for _, list := range []struct {
		phase string
		steps []scenario.Step
	}{
		{"steps", sc.Steps},
		{"assertions", sc.Assertions},
		{"after", sc.After},
	} {
		for i := range list.steps {
			step := &list.steps[i]
			if step.Type != "event/publish" {
				continue
			}
			v.checkPublish(sf.Path, indexPath("$."+list.phase, i), step, sc.Variables)
		}
	}
}

// checkPublish checks the payload of one event/publish step.
func (v *validation) checkPublish(scenarioPath, stepPath string, step *scenario.Step, vars map[string]any) {
	exchange, err := renderTemplate(step.Exchange, vars)
	if err != nil || strings.Contains(exchange, placeholderText) {
		return
	}

	file, base := scenarioPath, stepPath+".data"
	var payload any
	var placeholders map[string]bool
	var ok bool
	if step.DataFile != "" {
		dataFile, err := renderTemplate(step.DataFile, vars)
		if err != nil || strings.Contains(dataFile, placeholderText) {
			return
		}
		file, base = v.cfg.PayloadPath(dataFile), "$"
		payload, placeholders, ok = renderPayloadFile(file, vars)
	} else {
		payload, placeholders, ok = renderInlinePayload(step.Data, vars)
	}
	if !ok {
		return
	}

	results, covered := checkEvent(v.set.asyncapi, exchange, payload, placeholders)
	if !covered {
		v.addWarning(Warning{File: file, Path: base, Message: "no contract lists exchange " + exchange})
		return
	}
	for _, r := range results {
		v.addFinding(Finding{File: file, Path: joinPath(base, r.Path), Rule: r.Rule, Contract: r.Contract})
	}
}

// sort orders the result, so the output is the same on every run.
func (r *Result) sort() {
	sort.SliceStable(r.Findings, func(i, j int) bool {
		return r.Findings[i].String() < r.Findings[j].String()
	})
	sort.SliceStable(r.Warnings, func(i, j int) bool {
		return r.Warnings[i].String() < r.Warnings[j].String()
	})
}

// placeholderText stands in for a value that has no value at validation time:
// a message reference of SDD section 6.4, or a variable that the scenario does
// not define.
const placeholderText = "__citadel_placeholder__"

// templateActionPattern matches one template action.
var templateActionPattern = regexp.MustCompile(`(?s)\{\{.*?\}\}`)

// rootReferencePattern matches the first segment of a field reference inside
// a template action, for example submitted in .submitted.id.
var rootReferencePattern = regexp.MustCompile(`(?:^|[^A-Za-z0-9_)\]"])\.([A-Za-z_][A-Za-z0-9_]*)`)

// renderTemplate renders a template with the scenario variables. An action
// that reads a name the variables do not hold becomes the placeholder.
func renderTemplate(s string, vars map[string]any) (string, error) {
	if !strings.Contains(s, "{{") {
		return s, nil
	}
	replaced := templateActionPattern.ReplaceAllStringFunc(s, func(action string) string {
		for _, m := range rootReferencePattern.FindAllStringSubmatch(action, -1) {
			if _, ok := vars[m[1]]; !ok {
				return placeholderText
			}
		}
		return action
	})
	return scenario.RenderString(replaced, vars)
}

// renderPayloadFile renders a payload file and decodes it. The last result is
// false when the file does not render to JSON. Check 3 and check 11 of SDD
// section 13 report that case.
func renderPayloadFile(path string, vars map[string]any) (any, map[string]bool, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, false
	}
	rendered, err := renderTemplate(string(data), vars)
	if err != nil {
		return nil, nil, false
	}
	value, err := decodeJSON([]byte(quoteBarePlaceholders(rendered)))
	if err != nil {
		return nil, nil, false
	}
	return value, placeholderPaths(value), true
}

// renderInlinePayload renders an inline data payload and decodes it in the form
// that a payload file takes.
func renderInlinePayload(data any, vars map[string]any) (any, map[string]bool, bool) {
	rendered, err := renderValue(normalizeYAML(data), vars)
	if err != nil {
		return nil, nil, false
	}
	encoded, err := marshalJSON(rendered)
	if err != nil {
		return nil, nil, false
	}
	value, err := decodeJSON(encoded)
	if err != nil {
		return nil, nil, false
	}
	return value, placeholderPaths(value), true
}

// renderValue renders every string inside a nested value.
func renderValue(v any, vars map[string]any) (any, error) {
	switch value := v.(type) {
	case string:
		return renderTemplate(value, vars)
	case map[string]any:
		out := make(map[string]any, len(value))
		for k, item := range value {
			rendered, err := renderValue(item, vars)
			if err != nil {
				return nil, err
			}
			out[k] = rendered
		}
		return out, nil
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			rendered, err := renderValue(item, vars)
			if err != nil {
				return nil, err
			}
			out[i] = rendered
		}
		return out, nil
	}
	return v, nil
}

// quoteBarePlaceholders puts quotes around a placeholder that stands outside a
// JSON string, where the template substitutes a number or an object. The
// payload is then JSON, and the placeholder is a string value.
func quoteBarePlaceholders(s string) string {
	var sb strings.Builder
	inString, escaped := false, false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case inString && escaped:
			escaped = false
		case inString && ch == '\\':
			escaped = true
		case ch == '"':
			inString = !inString
		case !inString && strings.HasPrefix(s[i:], placeholderText):
			sb.WriteString(strconv.Quote(placeholderText))
			i += len(placeholderText) - 1
			continue
		}
		sb.WriteByte(ch)
	}
	return sb.String()
}

// placeholderPaths returns the JSON path of every string that holds the
// placeholder.
func placeholderPaths(value any) map[string]bool {
	paths := map[string]bool{}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch item := v.(type) {
		case string:
			if strings.Contains(item, placeholderText) {
				paths[path] = true
			}
		case map[string]any:
			for k, child := range item {
				walk(childPath(path, k), child)
			}
		case []any:
			for i, child := range item {
				walk(indexPath(path, i), child)
			}
		}
	}
	walk("$", value)
	return paths
}

// issue is one rule that a value breaks, at a JSON path relative to the value
// that the validator received.
type issue struct {
	Path string
	Rule string
	// inBody marks an OpenAPI issue whose path is relative to the response
	// body and not to the mapping.
	inBody bool
}

// decodeJSON decodes a JSON document and keeps every number as a json.Number,
// so the GraphQL check can tell an integer from a float.
func decodeJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("invalid content after the top-level value")
	}
	return v, nil
}

// plainKeyPattern matches a member name that a JSON path can write after a dot.
var plainKeyPattern = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$-]*$`)

// childPath returns the JSON path of member key below base.
func childPath(base, key string) string {
	if plainKeyPattern.MatchString(key) {
		return base + "." + key
	}
	return base + "[" + strconv.Quote(key) + "]"
}

// indexPath returns the JSON path of element i below base.
func indexPath(base string, i int) string {
	return base + "[" + strconv.Itoa(i) + "]"
}

// joinPath appends a path relative to "$" to base.
func joinPath(base, rel string) string {
	return base + strings.TrimPrefix(rel, "$")
}

// decodeDocument decodes a YAML or JSON document into the form that decodeJSON
// returns. A YAML mapping can have a key that is not a string, for example a
// status code, so every key becomes its text.
func decodeDocument(data []byte) (any, error) {
	var raw any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	encoded, err := marshalJSON(normalizeYAML(raw))
	if err != nil {
		return nil, err
	}
	return decodeJSON(encoded)
}

// normalizeYAML converts every mapping of a decoded YAML value to a map with
// string keys.
func normalizeYAML(v any) any {
	switch value := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(value))
		for k, item := range value {
			out[k] = normalizeYAML(item)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(value))
		for k, item := range value {
			out[fmt.Sprint(k)] = normalizeYAML(item)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = normalizeYAML(item)
		}
		return out
	}
	return v
}

// marshalJSON encodes a value as JSON without HTML escapes.
func marshalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(normalizeYAML(v)); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// maxRefDepth bounds a chain of $ref, so a cycle cannot loop for ever.
const maxRefDepth = 32

// resolveLocalRef follows a chain of local $ref members from node. It returns
// the target and its JSON pointer. A ref to another document stays as it is.
func resolveLocalRef(doc, node any, pointer string) (any, string) {
	for range maxRefDepth {
		object, ok := node.(map[string]any)
		if !ok {
			break
		}
		ref, ok := object["$ref"].(string)
		if !ok || !strings.HasPrefix(ref, "#") {
			break
		}
		target, err := url.PathUnescape(strings.TrimPrefix(ref, "#"))
		if err != nil {
			break
		}
		node, pointer = lookupPointer(doc, target), target
	}
	return node, pointer
}

// lookupPointer returns the value at a JSON pointer, or nil.
func lookupPointer(doc any, pointer string) any {
	if pointer == "" {
		return doc
	}
	current := doc
	for _, token := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		token = strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
		switch value := current.(type) {
		case map[string]any:
			current = value[token]
		case []any:
			i := atoi(token)
			if i < 0 || i >= len(value) {
				return nil
			}
			current = value[i]
		default:
			return nil
		}
	}
	return current
}

// pointerJoin appends escaped tokens to a JSON pointer.
func pointerJoin(base string, tokens ...string) string {
	var sb strings.Builder
	sb.WriteString(base)
	for _, token := range tokens {
		sb.WriteByte('/')
		token = strings.ReplaceAll(strings.ReplaceAll(token, "~", "~0"), "/", "~1")
		sb.WriteString(url.PathEscape(token))
	}
	return sb.String()
}

// itoa formats an index.
func itoa(i int) string { return strconv.Itoa(i) }

// atoi parses an index, or returns -1.
func atoi(s string) int {
	i, err := strconv.Atoi(s)
	if err != nil {
		return -1
	}
	return i
}

// quote returns s in double quotes.
func quote(s string) string { return strconv.Quote(s) }
