package contracts

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"

	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
)

// graphQLContract is a loaded GraphQL schema.
type graphQLContract struct {
	name   string
	schema *ast.Schema
}

// loadGraphQLContract parses and checks an SDL document.
func loadGraphQLContract(name string, sdl []byte) (*graphQLContract, error) {
	schema, err := gqlparser.LoadSchema(&ast.Source{Name: name + ".graphql", Input: string(sdl)})
	if err != nil {
		return nil, invalidf("contract %q: load the GraphQL schema: %v", name, err)
	}
	return &graphQLContract{name: name, schema: schema}, nil
}

// checkResponse walks a GraphQL response body against the schema, as section
// 6.1 of docs/contracts-design.md specifies. The stub holds no query, so the
// walk follows the response and not an operation.
func (c *graphQLContract) checkResponse(body any) []issue {
	root, ok := body.(map[string]any)
	if !ok {
		return []issue{{Path: "$", Rule: "the response body is not an object"}}
	}
	data, present := root["data"]
	if !present || data == nil {
		return nil
	}
	fields, ok := data.(map[string]any)
	if !ok {
		return []issue{{Path: "$.data", Rule: "data is not an object"}}
	}

	var issues []issue
	for _, key := range sortedKeys(fields) {
		path := childPath("$.data", key)
		if key == "__typename" {
			continue
		}
		field := c.rootField(key)
		if field == nil {
			issues = append(issues, issue{Path: path, Rule: c.rootAbsentRule()})
			continue
		}
		issues = append(issues, c.checkValue(path, fields[key], field.Type)...)
	}
	return issues
}

// rootField returns the field of Query with the given name, or the field of
// Mutation when Query has no such field.
func (c *graphQLContract) rootField(name string) *ast.FieldDefinition {
	for _, root := range []*ast.Definition{c.schema.Query, c.schema.Mutation} {
		if root == nil {
			continue
		}
		if field := root.Fields.ForName(name); field != nil {
			return field
		}
	}
	return nil
}

// rootAbsentRule names the root types that a top level field is absent from.
func (c *graphQLContract) rootAbsentRule() string {
	if c.schema.Mutation == nil {
		return "field is absent from type Query. An alias is not supported."
	}
	return "field is absent from types Query and Mutation. An alias is not supported."
}

// checkValue checks one value against a field type.
func (c *graphQLContract) checkValue(path string, value any, typ *ast.Type) []issue {
	if value == nil {
		if typ.NonNull {
			return []issue{{Path: path, Rule: fmt.Sprintf("null value for the non-null type %s", typ.String())}}
		}
		return nil
	}
	if typ.Elem != nil {
		list, ok := value.([]any)
		if !ok {
			return []issue{{Path: path, Rule: fmt.Sprintf("value is not a list for the list type %s", typ.String())}}
		}
		var issues []issue
		for i, item := range list {
			issues = append(issues, c.checkValue(indexPath(path, i), item, typ.Elem)...)
		}
		return issues
	}

	def := c.schema.Types[typ.NamedType]
	if def == nil {
		return nil
	}
	switch def.Kind {
	case ast.Scalar:
		return checkScalar(path, value, def.Name)
	case ast.Enum:
		s, ok := value.(string)
		if !ok || def.EnumValues.ForName(s) == nil {
			return []issue{{Path: path, Rule: fmt.Sprintf("value %v is not a value of enum %s", value, def.Name)}}
		}
		return nil
	case ast.Object, ast.Interface, ast.Union:
		object, ok := value.(map[string]any)
		if !ok {
			return []issue{{Path: path, Rule: fmt.Sprintf("value is not an object for the type %s", def.Name)}}
		}
		return c.checkObject(path, object, def)
	}
	return nil
}

// checkObject checks the members of an object against a composite type.
func (c *graphQLContract) checkObject(path string, object map[string]any, def *ast.Definition) []issue {
	var issues []issue
	current := def
	if raw, present := object["__typename"]; present {
		typePath := childPath(path, "__typename")
		name, _ := raw.(string)
		switch {
		case def.IsAbstractType():
			concrete := c.possibleType(def, name)
			if concrete == nil {
				return []issue{{Path: typePath, Rule: fmt.Sprintf("__typename %v is not a possible type of %s", raw, def.Name)}}
			}
			current = concrete
		case name != def.Name:
			return []issue{{Path: typePath, Rule: fmt.Sprintf("__typename %v is not type %s", raw, def.Name)}}
		}
	}

	for _, key := range sortedKeys(object) {
		if key == "__typename" {
			continue
		}
		fieldPath := childPath(path, key)
		field, rule := c.fieldOf(current, key)
		if field == nil {
			issues = append(issues, issue{Path: fieldPath, Rule: rule})
			continue
		}
		issues = append(issues, c.checkValue(fieldPath, object[key], field.Type)...)
	}
	return issues
}

// possibleType returns the possible type of an abstract type with the given
// name, or nil.
func (c *graphQLContract) possibleType(def *ast.Definition, name string) *ast.Definition {
	for _, candidate := range c.schema.PossibleTypes[def.Name] {
		if candidate.Name == name {
			return candidate
		}
	}
	return nil
}

// fieldOf returns the field of a type with the given name, or nil and the rule
// that the member breaks. An abstract type with no __typename has only the
// fields that every possible type has.
func (c *graphQLContract) fieldOf(def *ast.Definition, name string) (*ast.FieldDefinition, string) {
	if !def.IsAbstractType() {
		if field := def.Fields.ForName(name); field != nil {
			return field, ""
		}
		return nil, fmt.Sprintf("field is absent from type %s. An alias is not supported.", def.Name)
	}

	possible := c.schema.PossibleTypes[def.Name]
	for _, candidate := range possible {
		if candidate.Fields.ForName(name) == nil {
			return nil, fmt.Sprintf("field is absent from a possible type of %s. Add __typename to select the type.", def.Name)
		}
	}
	if field := def.Fields.ForName(name); field != nil {
		return field, ""
	}
	if len(possible) > 0 {
		return possible[0].Fields.ForName(name), ""
	}
	return nil, fmt.Sprintf("field is absent from type %s. An alias is not supported.", def.Name)
}

// checkScalar checks a value against a built-in scalar. A custom scalar takes
// any value.
func checkScalar(path string, value any, scalar string) []issue {
	var ok bool
	switch scalar {
	case "Int":
		ok = isInt32(value)
	case "Float":
		_, ok = value.(json.Number)
	case "String":
		_, ok = value.(string)
	case "Boolean":
		_, ok = value.(bool)
	case "ID":
		_, isString := value.(string)
		ok = isString || isInteger(value)
	default:
		return nil
	}
	if ok {
		return nil
	}
	article := "a"
	if scalar == "Int" || scalar == "ID" {
		article = "an"
	}
	rule := fmt.Sprintf("value %v is not %s %s", value, article, scalar)
	if scalar == "Int" {
		rule += " within 32 bits"
	}
	return []issue{{Path: path, Rule: rule}}
}

// isInteger reports whether a decoded value is an integer number.
func isInteger(value any) bool {
	n, ok := value.(json.Number)
	if !ok {
		return false
	}
	_, err := n.Int64()
	return err == nil
}

// isInt32 reports whether a decoded value is an integer within 32 bits.
func isInt32(value any) bool {
	n, ok := value.(json.Number)
	if !ok {
		return false
	}
	i, err := n.Int64()
	return err == nil && i >= math.MinInt32 && i <= math.MaxInt32
}

// sortedKeys returns the keys of an object in order, so a finding list is the
// same on every run.
func sortedKeys(object map[string]any) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
