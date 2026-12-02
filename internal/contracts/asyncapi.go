package contracts

import (
	"bytes"
	"errors"
	"net/url"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// asyncAPIContract is a loaded AsyncAPI 2.x document.
type asyncAPIContract struct {
	name     string
	scope    string
	doc      any
	url      string
	compiler *jsonschema.Compiler
	channels map[string][]asyncMessage
	compiled map[string]*jsonschema.Schema
}

// asyncMessage is one message of a channel, after $ref resolution.
type asyncMessage struct {
	id      string
	pointer string
	payload any
}

// contractIssue is an issue that one contract reports.
type contractIssue struct {
	Contract string
	issue
}

// loadAsyncAPIContract parses an AsyncAPI document in YAML or JSON and indexes
// its messages by channel. The direction keys publish and subscribe carry no
// meaning, so the messages of both count.
func loadAsyncAPIContract(name string, data []byte, scope string) (*asyncAPIContract, error) {
	doc, err := decodeDocument(data)
	if err != nil {
		return nil, invalidf("contract %q: parse the AsyncAPI document: %v", name, err)
	}
	root, _ := doc.(map[string]any)
	version, _ := root["asyncapi"].(string)
	if !strings.HasPrefix(version, "2.") {
		return nil, invalidf("contract %q: unsupported AsyncAPI version %q; Citadel reads AsyncAPI 2.x", name, version)
	}

	c := &asyncAPIContract{
		name:     name,
		scope:    scope,
		doc:      doc,
		url:      "file:///citadel-contracts/" + url.PathEscape(name) + ".json",
		compiler: jsonschema.NewCompiler(),
		channels: map[string][]asyncMessage{},
		compiled: map[string]*jsonschema.Schema{},
	}
	c.compiler.DefaultDraft(jsonschema.Draft7)
	if err := c.compiler.AddResource(c.url, doc); err != nil {
		return nil, invalidf("contract %q: add the AsyncAPI document: %v", name, err)
	}

	channels, _ := root["channels"].(map[string]any)
	for channel, raw := range channels {
		item, itemPointer := resolveLocalRef(doc, raw, pointerJoin("", "channels", channel))
		object, _ := item.(map[string]any)
		seen := map[string]bool{}
		for _, direction := range []string{"publish", "subscribe"} {
			operation, _ := object[direction].(map[string]any)
			if operation == nil {
				continue
			}
			base := pointerJoin(itemPointer, direction, "message")
			for _, msg := range collectMessages(doc, operation["message"], base) {
				if seen[msg.pointer] {
					continue
				}
				seen[msg.pointer] = true
				c.channels[channel] = append(c.channels[channel], msg)
			}
		}
	}
	return c, nil
}

// collectMessages returns the messages of an operation. A message is an
// object, a $ref, or a oneOf list of either.
func collectMessages(doc, raw any, pointer string) []asyncMessage {
	resolved, at := resolveLocalRef(doc, raw, pointer)
	object, ok := resolved.(map[string]any)
	if !ok {
		return nil
	}
	if list, isList := object["oneOf"].([]any); isList {
		var out []asyncMessage
		for i, item := range list {
			out = append(out, collectMessages(doc, item, pointerJoin(at, "oneOf", itoa(i)))...)
		}
		return out
	}
	payload, _ := resolveLocalRef(doc, object["payload"], pointerJoin(at, "payload"))
	return []asyncMessage{{id: messageID(object), pointer: at, payload: payload}}
}

// messageID returns the name of a message, then its messageId, then its title.
func messageID(object map[string]any) string {
	for _, key := range []string{"name", "messageId", "title"} {
		if s, ok := object[key].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// checkEvent checks one payload against every AsyncAPI contract, as section
// 6.2 of docs/contracts-design.md specifies. It returns the issues of every
// candidate when no candidate accepts the payload, and reports false when no
// contract lists the exchange.
func checkEvent(contracts []*asyncAPIContract, exchange string, payload any, placeholders map[string]bool) ([]contractIssue, bool) {
	object, _ := payload.(map[string]any)
	eventType, hasType := object["type"].(string)
	if placeholders["$.type"] {
		hasType = false
	}

	type candidate struct {
		contract *asyncAPIContract
		message  asyncMessage
	}
	var candidates []candidate
	var listing []string
	for _, c := range contracts {
		messages, ok := c.channels[exchange]
		if !ok {
			continue
		}
		listing = append(listing, c.name)
		for _, msg := range matchMessages(messages, eventType, hasType) {
			candidates = append(candidates, candidate{c, msg})
		}
	}
	if len(listing) == 0 {
		return nil, false
	}
	if len(candidates) == 0 {
		rule := "type " + quote(eventType) + " is not a message of channel " + exchange
		if !hasType {
			rule = "the payload has no type member, and channel " + exchange + " holds more than one message"
		}
		return []contractIssue{{Contract: strings.Join(listing, ", "), issue: issue{Path: "$.type", Rule: rule}}}, true
	}

	var all []contractIssue
	for _, cand := range candidates {
		var found []contractIssue
		for _, is := range cand.contract.checkPayload(cand.message, payload) {
			if !underPlaceholder(is.Path, placeholders) {
				found = append(found, contractIssue{Contract: cand.contract.name, issue: is})
			}
		}
		if len(found) == 0 {
			return nil, true
		}
		all = append(all, found...)
	}
	return all, true
}

// matchMessages returns the messages whose identifier equals the event type.
// When none matches and the channel has one message, that message is the
// candidate.
func matchMessages(messages []asyncMessage, eventType string, hasType bool) []asyncMessage {
	var out []asyncMessage
	if hasType {
		for _, msg := range messages {
			if msg.id == eventType {
				out = append(out, msg)
			}
		}
	}
	if len(out) == 0 && len(messages) == 1 {
		return messages
	}
	return out
}

// checkPayload validates a payload against the payload schema of a message.
func (c *asyncAPIContract) checkPayload(msg asyncMessage, payload any) []issue {
	scope := c.scope
	if scope == ScopeAuto {
		scope = ScopeData
		if props, ok := propertiesOf(c.doc, msg.payload); ok && (props["specversion"] != nil || props["data"] != nil) {
			scope = ScopeEnvelope
		}
	}

	instance, base := payload, "$"
	if scope == ScopeData {
		object, _ := payload.(map[string]any)
		data, present := object["data"]
		if !present {
			return []issue{{Path: "$.data", Rule: "the payload has no data member, and the contract describes the data member"}}
		}
		instance, base = data, "$.data"
	}

	schema, err := c.schema(pointerJoin(msg.pointer, "payload"))
	if err != nil {
		return []issue{{Path: base, Rule: "the payload schema does not compile: " + err.Error()}}
	}
	normalized, err := toSchemaInstance(instance)
	if err != nil {
		return []issue{{Path: base, Rule: "the payload is not JSON: " + err.Error()}}
	}
	if err := schema.Validate(normalized); err != nil {
		return schemaIssues(err, instance, base)
	}
	return nil
}

// schema compiles the schema at a JSON pointer of the document once.
func (c *asyncAPIContract) schema(pointer string) (*jsonschema.Schema, error) {
	if s, ok := c.compiled[pointer]; ok {
		return s, nil
	}
	s, err := c.compiler.Compile(c.url + "#" + pointer)
	if err != nil {
		return nil, err
	}
	c.compiled[pointer] = s
	return s, nil
}

// schemaIssues turns a validation error into one issue for each failed rule.
func schemaIssues(err error, instance any, base string) []issue {
	var verr *jsonschema.ValidationError
	if !errors.As(err, &verr) {
		return []issue{{Path: base, Rule: err.Error()}}
	}
	var out []issue
	seen := map[issue]bool{}
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) > 0 {
			for _, cause := range e.Causes {
				walk(cause)
			}
			return
		}
		is := issue{Path: instancePath(instance, e.InstanceLocation, base), Rule: leafMessage(e)}
		if !seen[is] {
			seen[is] = true
			out = append(out, is)
		}
	}
	walk(verr)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Rule < out[j].Rule
	})
	return out
}

// leafMessage returns the message of a validation error with no cause.
func leafMessage(e *jsonschema.ValidationError) string {
	if out := e.BasicOutput(); out != nil && out.Error != nil {
		return out.Error.String()
	}
	return e.Error()
}

// instancePath turns the instance location of a validation error into a JSON
// path. It walks the instance, because a location token does not say whether
// it is an array index or a member name.
func instancePath(instance any, location []string, base string) string {
	path, current := base, instance
	for _, token := range location {
		switch value := current.(type) {
		case []any:
			i := atoi(token)
			path = indexPath(path, i)
			if i >= 0 && i < len(value) {
				current = value[i]
			} else {
				current = nil
			}
		case map[string]any:
			path = childPath(path, token)
			current = value[token]
		default:
			path = childPath(path, token)
			current = nil
		}
	}
	return path
}

// underPlaceholder reports whether a path is a placeholder value or lies below
// one.
func underPlaceholder(path string, placeholders map[string]bool) bool {
	for p := range placeholders {
		if path == p || strings.HasPrefix(path, p+".") || strings.HasPrefix(path, p+"[") {
			return true
		}
	}
	return false
}

// propertiesOf returns the properties of a schema object after local $ref
// resolution.
func propertiesOf(doc, schema any) (map[string]any, bool) {
	resolved, _ := resolveLocalRef(doc, schema, "")
	object, ok := resolved.(map[string]any)
	if !ok {
		return nil, false
	}
	props, ok := object["properties"].(map[string]any)
	return props, ok
}

// toSchemaInstance converts a decoded value into the form the JSON Schema
// validator reads.
func toSchemaInstance(v any) (any, error) {
	data, err := marshalJSON(v)
	if err != nil {
		return nil, err
	}
	return jsonschema.UnmarshalJSON(bytes.NewReader(data))
}
