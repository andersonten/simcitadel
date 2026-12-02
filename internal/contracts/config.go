// Package contracts pulls upstream contracts and checks the simulation content
// against them, as docs/contracts-design.md specifies.
package contracts

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/andersonten/simcitadel/internal/config"
)

// The contract types of docs/contracts-design.md section 4.
const (
	TypeOpenAPI  = "openapi"
	TypeAsyncAPI = "asyncapi"
	TypeGraphQL  = "graphql"
)

// The payload scopes of docs/contracts-design.md section 6.2.
const (
	ScopeAuto     = "auto"
	ScopeEnvelope = "envelope"
	ScopeData     = "data"
)

// DefaultStubPath is the request path of a GraphQL stub when an entry sets no
// stubPath.
const DefaultStubPath = "/graphql"

// lockFileName is the lock file that contracts pull writes in the contract
// directory.
const lockFileName = "contracts.lock.json"

// InvalidError marks a failure that SDD section 4.4 gives exit 2.
type InvalidError struct {
	Msg string
}

func (e *InvalidError) Error() string { return e.Msg }

// SourceError marks a contract source that does not answer, answers with an
// error status, or rejects the token. SDD section 4.4 gives it exit 3.
type SourceError struct {
	Msg string
}

func (e *SourceError) Error() string { return e.Msg }

// invalidf returns an InvalidError with a formatted message.
func invalidf(format string, args ...any) error {
	return &InvalidError{Msg: fmt.Sprintf(format, args...)}
}

// EntityRef is a Backstage entity reference.
type EntityRef struct {
	Kind      string
	Namespace string
	Name      string
}

// String returns the reference in its full form, kind:namespace/name.
func (r EntityRef) String() string {
	return r.Kind + ":" + r.Namespace + "/" + r.Name
}

// ParseEntityRef parses a reference of the form [kind:][namespace/]name. The
// kind defaults to api and the namespace defaults to default.
func ParseEntityRef(s string) (EntityRef, error) {
	ref := EntityRef{Kind: "api", Namespace: "default"}
	rest := s
	if kind, after, found := strings.Cut(rest, ":"); found {
		ref.Kind, rest = kind, after
	}
	if namespace, after, found := strings.Cut(rest, "/"); found {
		ref.Namespace, rest = namespace, after
	}
	ref.Name = rest
	if ref.Kind == "" || ref.Namespace == "" || ref.Name == "" || strings.ContainsAny(ref.Name, ":/") {
		return EntityRef{}, fmt.Errorf("entity ref %q is not of the form [kind:][namespace/]name", s)
	}
	return ref, nil
}

// API is one resolved entry of contracts.apis.
type API struct {
	Name       string
	Backstage  *EntityRef
	Introspect *config.IntrospectSource

	PathPrefix   string
	PayloadScope string
	StubPath     string
}

// Settings is the resolved contracts block.
type Settings struct {
	Dir       string
	Strict    bool
	Backstage *config.BackstageConfig
	APIs      []API
}

// apiNamePattern holds an entry name to a safe file name, because the name is
// also the file name in the contract directory.
var apiNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// defaultReferencePattern matches a ${VAR:-default} reference, which an
// address must not use.
var defaultReferencePattern = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*:-[^}]*\}`)

// Resolve checks the contracts block of cfg against section 4 of
// docs/contracts-design.md. It returns nil when the configuration has no
// contracts block. Every failure is an InvalidError.
func Resolve(cfg *config.CitadelConfig) (*Settings, error) {
	if cfg == nil || cfg.Contracts == nil {
		return nil, nil
	}
	c := cfg.Contracts
	s := &Settings{Dir: cfg.ContractsDir(), Strict: c.Strict, Backstage: c.Backstage}

	seen := map[string]bool{}
	for i, entry := range c.APIs {
		api, err := resolveAPI(entry)
		if err != nil {
			return nil, invalidf("contracts.apis[%d]: %v", i, err)
		}
		if seen[api.Name] {
			return nil, invalidf("contracts.apis[%d]: name %q is not unique", i, api.Name)
		}
		seen[api.Name] = true
		s.APIs = append(s.APIs, api)
	}
	return s, nil
}

// resolveAPI checks one entry and returns it resolved.
func resolveAPI(entry config.ContractAPI) (API, error) {
	if !apiNamePattern.MatchString(entry.Name) || entry.Name+".json" == lockFileName {
		return API{}, fmt.Errorf("name %q must be a file name of letters, digits, '.', '_' and '-'", entry.Name)
	}
	api := API{
		Name:         entry.Name,
		Introspect:   entry.Introspect,
		PathPrefix:   entry.PathPrefix,
		PayloadScope: entry.PayloadScope,
		StubPath:     entry.StubPath,
	}

	hasBackstage := entry.Backstage != ""
	if hasBackstage == (entry.Introspect != nil) {
		return API{}, fmt.Errorf("entry %q must have exactly one source key: backstage or introspect", entry.Name)
	}
	if hasBackstage {
		ref, err := ParseEntityRef(entry.Backstage)
		if err != nil {
			return API{}, fmt.Errorf("entry %q: %w", entry.Name, err)
		}
		api.Backstage = &ref
	} else {
		if entry.Introspect.URL == "" {
			return API{}, fmt.Errorf("entry %q: introspect.url is required", entry.Name)
		}
		if defaultReferencePattern.MatchString(entry.Introspect.URL) {
			return API{}, fmt.Errorf("entry %q: address field introspect.url must not use a default reference (:-)", entry.Name)
		}
	}

	switch api.PayloadScope {
	case "", ScopeAuto, ScopeEnvelope, ScopeData:
	default:
		return API{}, fmt.Errorf("entry %q: payloadScope must be auto, envelope or data, got %q", entry.Name, api.PayloadScope)
	}

	if keys := api.typeKeys(); len(keys) > 1 {
		return API{}, fmt.Errorf("entry %q: %s apply to different contract types", entry.Name, strings.Join(keys, " and "))
	}
	if api.Introspect != nil {
		if err := api.CheckType(TypeGraphQL); err != nil {
			return API{}, err
		}
	}
	return api, nil
}

// typeKeys returns the type-specific keys that the entry sets.
func (a API) typeKeys() []string {
	var keys []string
	if a.PathPrefix != "" {
		keys = append(keys, "pathPrefix")
	}
	if a.PayloadScope != "" {
		keys = append(keys, "payloadScope")
	}
	if a.StubPath != "" {
		keys = append(keys, "stubPath")
	}
	return keys
}

// CheckType returns an InvalidError when typ is not a legal contract type, or
// when the entry sets a key that applies to another type.
func (a API) CheckType(typ string) error {
	var wrong string
	switch typ {
	case TypeOpenAPI:
		if a.PayloadScope != "" {
			wrong = "payloadScope"
		} else if a.StubPath != "" {
			wrong = "stubPath"
		}
	case TypeAsyncAPI:
		if a.PathPrefix != "" {
			wrong = "pathPrefix"
		} else if a.StubPath != "" {
			wrong = "stubPath"
		}
	case TypeGraphQL:
		if a.PathPrefix != "" {
			wrong = "pathPrefix"
		} else if a.PayloadScope != "" {
			wrong = "payloadScope"
		}
	default:
		return invalidf("contract %q has the unsupported type %q; the legal types are openapi, asyncapi and graphql", a.Name, typ)
	}
	if wrong != "" {
		return invalidf("contract %q: %s does not apply to a contract of type %s", a.Name, wrong, typ)
	}
	return nil
}

// stubPath returns the request path of a GraphQL stub for the entry.
func (a API) stubPath() string {
	if a.StubPath == "" {
		return DefaultStubPath
	}
	return a.StubPath
}

// payloadScope returns the payload scope of the entry.
func (a API) payloadScope() string {
	if a.PayloadScope == "" {
		return ScopeAuto
	}
	return a.PayloadScope
}
