package contracts

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi2"
	"github.com/getkin/kin-openapi/openapi2conv"
	"github.com/getkin/kin-openapi/openapi3"
)

// openAPIContract is a loaded OpenAPI 3 document.
type openAPIContract struct {
	name      string
	prefix    string
	doc       *openapi3.T
	templates []pathTemplate
}

// pathTemplate is one path of the document, split into segments.
type pathTemplate struct {
	raw      string
	segments []string
	item     *openapi3.PathItem
}

// loadOpenAPIContract parses an OpenAPI 3 document, or converts a Swagger 2.0
// document to OpenAPI 3 first.
func loadOpenAPIContract(ctx context.Context, name string, data []byte, prefix string) (*openAPIContract, error) {
	decoded, err := decodeDocument(data)
	if err != nil {
		return nil, invalidf("contract %q: parse the OpenAPI document: %v", name, err)
	}
	root, _ := decoded.(map[string]any)

	loader := openapi3.NewLoader()
	loader.Context = ctx
	var doc *openapi3.T
	if version, _ := root["swagger"].(string); version != "" {
		doc, err = convertSwagger(loader, decoded)
	} else {
		doc, err = loader.LoadFromData(data)
	}
	if err != nil {
		return nil, invalidf("contract %q: load the OpenAPI document: %v", name, err)
	}

	c := &openAPIContract{name: name, prefix: strings.TrimRight(prefix, "/"), doc: doc}
	if doc.Paths != nil {
		for raw, item := range doc.Paths.Map() {
			c.templates = append(c.templates, pathTemplate{raw: raw, segments: splitPath(raw), item: item})
		}
	}
	sort.Slice(c.templates, func(i, j int) bool { return c.templates[i].raw < c.templates[j].raw })
	return c, nil
}

// convertSwagger converts a decoded Swagger 2.0 document to OpenAPI 3 and
// resolves its references.
func convertSwagger(loader *openapi3.Loader, decoded any) (*openapi3.T, error) {
	encoded, err := marshalJSON(decoded)
	if err != nil {
		return nil, err
	}
	var doc2 openapi2.T
	if err := json.Unmarshal(encoded, &doc2); err != nil {
		return nil, fmt.Errorf("decode the Swagger 2.0 document: %w", err)
	}
	doc, err := openapi2conv.ToV3(&doc2)
	if err != nil {
		return nil, fmt.Errorf("convert the Swagger 2.0 document: %w", err)
	}
	if err := loader.ResolveRefsIn(doc, nil); err != nil {
		return nil, fmt.Errorf("resolve the converted document: %w", err)
	}
	return doc, nil
}

// splitPath returns the segments of a path.
func splitPath(path string) []string {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

// isTemplateSegment reports whether a path segment holds a template parameter.
func isTemplateSegment(segment string) bool {
	return strings.Contains(segment, "{")
}

// match returns the path template that a stub route matches after the prefix
// is removed, or nil. When more than one template matches, the template with
// the most literal segments wins.
func (c *openAPIContract) match(route stubRoute) *pathTemplate {
	if route.pattern != "" {
		return c.matchPattern(route.pattern)
	}
	rest, ok := c.stripPrefix(route.path)
	if !ok {
		return nil
	}
	segments := splitPath(rest)

	var best *pathTemplate
	bestLiterals := -1
	for i := range c.templates {
		tmpl := &c.templates[i]
		literals, ok := matchSegments(tmpl.segments, segments, route.template)
		if ok && literals > bestLiterals {
			best, bestLiterals = tmpl, literals
		}
	}
	return best
}

// stripPrefix removes the path prefix of the entry from a stub path.
func (c *openAPIContract) stripPrefix(path string) (string, bool) {
	if c.prefix == "" {
		return path, true
	}
	if path == c.prefix {
		return "/", true
	}
	if strings.HasPrefix(path, c.prefix+"/") {
		return strings.TrimPrefix(path, c.prefix), true
	}
	return "", false
}

// matchSegments matches the segments of a stub path against a template. It
// returns the number of literal segments that matched.
func matchSegments(template, stub []string, stubIsTemplate bool) (int, bool) {
	if len(template) != len(stub) {
		return 0, false
	}
	literals := 0
	for i, segment := range template {
		switch {
		case isTemplateSegment(segment):
		case stubIsTemplate && isTemplateSegment(stub[i]):
			return 0, false
		case segment == stub[i]:
			literals++
		default:
			return 0, false
		}
	}
	return literals, true
}

// patternSamples are the values that stand in for a template segment when a
// stub has a urlPattern or urlPathPattern.
var patternSamples = []string{"1", "00000000-0000-0000-0000-000000000000", "a"}

// matchPattern returns the template whose path, with each template segment
// replaced by a sample value, matches a stub pattern.
func (c *openAPIContract) matchPattern(pattern string) *pathTemplate {
	re, err := regexp.Compile("^(?:" + pattern + ")$")
	if err != nil {
		return nil
	}
	var best *pathTemplate
	bestLiterals := -1
	for i := range c.templates {
		tmpl := &c.templates[i]
		for _, sample := range patternSamples {
			literals := 0
			parts := make([]string, len(tmpl.segments))
			for j, segment := range tmpl.segments {
				if isTemplateSegment(segment) {
					parts[j] = sample
					continue
				}
				parts[j] = segment
				literals++
			}
			if re.MatchString(c.prefix+"/"+strings.Join(parts, "/")) && literals > bestLiterals {
				best, bestLiterals = tmpl, literals
				break
			}
		}
	}
	return best
}

// checkResponse checks the status and the JSON body of a stub against the
// operation of a path template, as rules 4 and 5 of section 6.3 of
// docs/contracts-design.md specify. A body issue has a path relative to the
// body, and another issue has a path relative to the mapping.
func (c *openAPIContract) checkResponse(tmpl *pathTemplate, method string, status int, body any, hasBody bool) []issue {
	method = strings.ToUpper(method)
	operation := tmpl.item.GetOperation(method)
	if operation == nil {
		return []issue{{Path: "$.request.method", Rule: fmt.Sprintf("operation %s %s is absent from the contract", method, tmpl.raw)}}
	}

	var response *openapi3.ResponseRef
	if operation.Responses != nil {
		response = operation.Responses.Status(status)
		if response == nil {
			response = operation.Responses.Default()
		}
	}
	if response == nil || response.Value == nil {
		return []issue{{Path: "$.response.status", Rule: fmt.Sprintf(
			"status %d is not a declared response of %s %s, and the operation declares no default", status, method, tmpl.raw)}}
	}

	if !hasBody {
		return nil
	}
	media := response.Value.Content.Get("application/json")
	if media == nil || media.Schema == nil || media.Schema.Value == nil {
		return nil
	}
	plain, err := plainJSON(body)
	if err != nil {
		return []issue{{Path: "$", Rule: "the body is not JSON: " + err.Error(), inBody: true}}
	}
	if err := media.Schema.Value.VisitJSON(plain, openapi3.MultiErrors()); err != nil {
		var issues []issue
		flattenSchemaError(err, plain, &issues)
		return issues
	}
	return nil
}

// flattenSchemaError turns a schema validation error into one issue for each
// failed rule.
func flattenSchemaError(err error, body any, out *[]issue) {
	switch e := err.(type) {
	case openapi3.MultiError:
		for _, item := range e {
			flattenSchemaError(item, body, out)
		}
	case *openapi3.SchemaError:
		*out = append(*out, issue{Path: instancePath(body, e.JSONPointer(), "$"), Rule: e.Reason, inBody: true})
	default:
		*out = append(*out, issue{Path: "$", Rule: err.Error(), inBody: true})
	}
}

// plainJSON converts a decoded value to the form that encoding/json returns,
// with float64 numbers, which the OpenAPI schema validator reads.
func plainJSON(v any) (any, error) {
	data, err := marshalJSON(v)
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// httpMethods lists the methods that a stub can name and an operation can
// declare.
var httpMethods = map[string]bool{
	http.MethodGet: true, http.MethodPut: true, http.MethodPost: true, http.MethodDelete: true,
	http.MethodOptions: true, http.MethodHead: true, http.MethodPatch: true, http.MethodTrace: true,
}
