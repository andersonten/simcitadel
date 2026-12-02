package contracts

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/formatter"
)

// introspectionQuery is the standard introspection query without the fields
// that older servers reject, for example specifiedByURL and isRepeatable.
const introspectionQuery = `query IntrospectionQuery {
  __schema {
    queryType { name }
    mutationType { name }
    subscriptionType { name }
    types { ...FullType }
    directives { name description locations args { ...InputValue } }
  }
}
fragment FullType on __Type {
  kind
  name
  description
  fields(includeDeprecated: true) {
    name
    description
    args { ...InputValue }
    type { ...TypeRef }
    isDeprecated
    deprecationReason
  }
  inputFields { ...InputValue }
  interfaces { ...TypeRef }
  enumValues(includeDeprecated: true) { name description isDeprecated deprecationReason }
  possibleTypes { ...TypeRef }
}
fragment InputValue on __InputValue {
  name
  description
  type { ...TypeRef }
  defaultValue
}
fragment TypeRef on __Type {
  kind
  name
  ofType { kind name ofType { kind name ofType { kind name ofType { kind name
    ofType { kind name ofType { kind name ofType { kind name ofType { kind name } } } } } } } }
}`

// builtinScalars are the scalars that every GraphQL schema has.
var builtinScalars = map[string]bool{"String": true, "Int": true, "Float": true, "Boolean": true, "ID": true}

// builtinDirectives are the directives that the gqlparser prelude defines or
// that the GraphQL specification reserves.
var builtinDirectives = map[string]bool{
	"skip": true, "include": true, "deprecated": true, "specifiedBy": true,
	"oneOf": true, "defer": true, "stream": true,
}

type introspectionResult struct {
	Data *struct {
		Schema *introspectionSchema `json:"__schema"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

type introspectionSchema struct {
	QueryType        *namedRef            `json:"queryType"`
	MutationType     *namedRef            `json:"mutationType"`
	SubscriptionType *namedRef            `json:"subscriptionType"`
	Types            []introspectionType  `json:"types"`
	Directives       []introspectionDirec `json:"directives"`
}

type namedRef struct {
	Name string `json:"name"`
}

type introspectionType struct {
	Kind          string               `json:"kind"`
	Name          string               `json:"name"`
	Description   *string              `json:"description"`
	Fields        []introspectionField `json:"fields"`
	InputFields   []inputValue         `json:"inputFields"`
	Interfaces    []typeRef            `json:"interfaces"`
	EnumValues    []enumValue          `json:"enumValues"`
	PossibleTypes []typeRef            `json:"possibleTypes"`
}

type introspectionField struct {
	Name              string       `json:"name"`
	Description       *string      `json:"description"`
	Args              []inputValue `json:"args"`
	Type              typeRef      `json:"type"`
	IsDeprecated      bool         `json:"isDeprecated"`
	DeprecationReason *string      `json:"deprecationReason"`
}

type inputValue struct {
	Name         string  `json:"name"`
	Description  *string `json:"description"`
	Type         typeRef `json:"type"`
	DefaultValue *string `json:"defaultValue"`
}

type enumValue struct {
	Name              string  `json:"name"`
	Description       *string `json:"description"`
	IsDeprecated      bool    `json:"isDeprecated"`
	DeprecationReason *string `json:"deprecationReason"`
}

type typeRef struct {
	Kind   string   `json:"kind"`
	Name   *string  `json:"name"`
	OfType *typeRef `json:"ofType"`
}

type introspectionDirec struct {
	Name        string       `json:"name"`
	Description *string      `json:"description"`
	Locations   []string     `json:"locations"`
	Args        []inputValue `json:"args"`
}

// introspectionSDL converts an introspection answer to SDL with the
// definitions sorted by name. An answer with errors and no schema is a
// SourceError.
func introspectionSDL(body []byte) ([]byte, error) {
	var result introspectionResult
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, &SourceError{Msg: fmt.Sprintf("decode the introspection answer: %v", err)}
	}
	if result.Data == nil || result.Data.Schema == nil {
		var msgs []string
		for _, e := range result.Errors {
			msgs = append(msgs, e.Message)
		}
		if len(msgs) == 0 {
			msgs = append(msgs, "the answer has no data.__schema")
		}
		return nil, &SourceError{Msg: "the gateway answers the introspection query with errors: " + strings.Join(msgs, "; ")}
	}

	sdl, err := writeSDL(result.Data.Schema)
	if err != nil {
		return nil, err
	}
	schema, err := gqlparser.LoadSchema(&ast.Source{Name: "introspection", Input: sdl})
	if err != nil {
		return nil, fmt.Errorf("load the converted schema: %w", err)
	}
	var out bytes.Buffer
	formatter.NewFormatter(&out).FormatSchema(schema)
	return out.Bytes(), nil
}

// sdlWriter builds SDL text.
type sdlWriter struct {
	strings.Builder
	err error
}

// writeSDL writes an introspected schema as SDL.
func writeSDL(s *introspectionSchema) (string, error) {
	w := &sdlWriter{}
	if s.QueryType == nil || s.QueryType.Name == "" {
		return "", fmt.Errorf("the schema has no query type")
	}
	w.schemaDefinition(s)

	types := append([]introspectionType(nil), s.Types...)
	sort.Slice(types, func(i, j int) bool { return types[i].Name < types[j].Name })
	for _, t := range types {
		if strings.HasPrefix(t.Name, "__") || (t.Kind == "SCALAR" && builtinScalars[t.Name]) {
			continue
		}
		w.typeDefinition(t)
	}

	directives := append([]introspectionDirec(nil), s.Directives...)
	sort.Slice(directives, func(i, j int) bool { return directives[i].Name < directives[j].Name })
	for _, d := range directives {
		if builtinDirectives[d.Name] {
			continue
		}
		w.description(d.Description, "")
		w.WriteString("directive @" + d.Name)
		w.arguments(d.Args)
		w.WriteString(" on " + strings.Join(d.Locations, " | ") + "\n\n")
	}
	return w.String(), w.err
}

// schemaDefinition writes a schema block when a root type has a name that
// differs from the default.
func (w *sdlWriter) schemaDefinition(s *introspectionSchema) {
	roots := []struct {
		op   string
		ref  *namedRef
		name string
	}{
		{"query", s.QueryType, "Query"},
		{"mutation", s.MutationType, "Mutation"},
		{"subscription", s.SubscriptionType, "Subscription"},
	}
	custom := false
	for _, r := range roots {
		if r.ref != nil && r.ref.Name != r.name {
			custom = true
		}
	}
	if !custom {
		return
	}
	w.WriteString("schema {\n")
	for _, r := range roots {
		if r.ref != nil {
			w.WriteString("  " + r.op + ": " + r.ref.Name + "\n")
		}
	}
	w.WriteString("}\n\n")
}

// typeDefinition writes one named type.
func (w *sdlWriter) typeDefinition(t introspectionType) {
	w.description(t.Description, "")
	switch t.Kind {
	case "SCALAR":
		w.WriteString("scalar " + t.Name + "\n\n")
	case "OBJECT", "INTERFACE":
		keyword := "type "
		if t.Kind == "INTERFACE" {
			keyword = "interface "
		}
		w.WriteString(keyword + t.Name)
		w.implements(t.Interfaces)
		w.WriteString(" {\n")
		for _, f := range t.Fields {
			w.description(f.Description, "  ")
			w.WriteString("  " + f.Name)
			w.arguments(f.Args)
			w.WriteString(": " + w.typeName(f.Type))
			w.deprecation(f.IsDeprecated, f.DeprecationReason)
			w.WriteString("\n")
		}
		w.WriteString("}\n\n")
	case "UNION":
		names := make([]string, 0, len(t.PossibleTypes))
		for _, p := range t.PossibleTypes {
			names = append(names, w.typeName(p))
		}
		w.WriteString("union " + t.Name + " = " + strings.Join(names, " | ") + "\n\n")
	case "ENUM":
		w.WriteString("enum " + t.Name + " {\n")
		for _, v := range t.EnumValues {
			w.description(v.Description, "  ")
			w.WriteString("  " + v.Name)
			w.deprecation(v.IsDeprecated, v.DeprecationReason)
			w.WriteString("\n")
		}
		w.WriteString("}\n\n")
	case "INPUT_OBJECT":
		w.WriteString("input " + t.Name + " {\n")
		for _, f := range t.InputFields {
			w.description(f.Description, "  ")
			w.WriteString("  ")
			w.inputValue(f)
			w.WriteString("\n")
		}
		w.WriteString("}\n\n")
	default:
		w.fail(fmt.Errorf("type %s has the unknown kind %q", t.Name, t.Kind))
	}
}

// implements writes the interfaces of a type.
func (w *sdlWriter) implements(refs []typeRef) {
	if len(refs) == 0 {
		return
	}
	names := make([]string, 0, len(refs))
	for _, r := range refs {
		names = append(names, w.typeName(r))
	}
	w.WriteString(" implements " + strings.Join(names, " & "))
}

// arguments writes an argument list.
func (w *sdlWriter) arguments(args []inputValue) {
	if len(args) == 0 {
		return
	}
	w.WriteString("(")
	for i, a := range args {
		if i > 0 {
			w.WriteString(", ")
		}
		w.inputValue(a)
	}
	w.WriteString(")")
}

// inputValue writes an argument or an input field with its default value. The
// introspection answer holds the default as GraphQL literal text.
func (w *sdlWriter) inputValue(v inputValue) {
	w.WriteString(v.Name + ": " + w.typeName(v.Type))
	if v.DefaultValue != nil {
		w.WriteString(" = " + *v.DefaultValue)
	}
}

// deprecation writes the deprecated directive.
func (w *sdlWriter) deprecation(deprecated bool, reason *string) {
	if !deprecated {
		return
	}
	w.WriteString(" @deprecated")
	if reason != nil {
		w.WriteString("(reason: " + graphQLString(*reason) + ")")
	}
}

// description writes a description as a GraphQL string.
func (w *sdlWriter) description(d *string, indent string) {
	if d == nil || *d == "" {
		return
	}
	w.WriteString(indent + graphQLString(*d) + "\n")
}

// typeName returns the SDL form of a type reference.
func (w *sdlWriter) typeName(r typeRef) string {
	switch r.Kind {
	case "NON_NULL", "LIST":
		if r.OfType == nil {
			w.fail(fmt.Errorf("a %s type reference has no ofType", r.Kind))
			return "Unknown"
		}
		inner := w.typeName(*r.OfType)
		if r.Kind == "LIST" {
			return "[" + inner + "]"
		}
		return inner + "!"
	}
	if r.Name == nil {
		w.fail(fmt.Errorf("a %s type reference has no name", r.Kind))
		return "Unknown"
	}
	return *r.Name
}

// fail keeps the first error.
func (w *sdlWriter) fail(err error) {
	if w.err == nil {
		w.err = err
	}
}

// graphQLString quotes s as a GraphQL string. The JSON string escapes are a
// subset of the GraphQL string escapes.
func graphQLString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}
