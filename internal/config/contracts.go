package config

import (
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// DefaultContractsPath is the contract directory of docs/contracts-design.md
// section 4.
const DefaultContractsPath = "./contracts"

// ContractsConfig holds the upstream contract block of
// docs/contracts-design.md section 4.
type ContractsConfig struct {
	Dir       string           `yaml:"dir"`
	Strict    bool             `yaml:"strict"`
	Backstage *BackstageConfig `yaml:"backstage"`
	APIs      []ContractAPI    `yaml:"apis"`
}

// BackstageConfig holds the Backstage catalog address and token. Load keeps
// both values as written, and only contracts pull resolves them with
// Interpolate, so validate runs with no token.
type BackstageConfig struct {
	URL   string `yaml:"url"`
	Token string `yaml:"token"`
}

// ContractAPI is one entry of contracts.apis.
type ContractAPI struct {
	Name         string            `yaml:"name"`
	Backstage    string            `yaml:"backstage"`
	Introspect   *IntrospectSource `yaml:"introspect"`
	PathPrefix   string            `yaml:"pathPrefix"`
	PayloadScope string            `yaml:"payloadScope"`
	StubPath     string            `yaml:"stubPath"`
}

// IntrospectSource holds a GraphQL address to introspect. Load keeps the
// values as written, for the same reason as BackstageConfig.
type IntrospectSource struct {
	URL     string            `yaml:"url"`
	Headers map[string]string `yaml:"headers"`
}

// ContractsDir resolves contracts.dir to a directory. A relative value resolves
// against the directory that holds the config file, as every paths entry does.
func (c *CitadelConfig) ContractsDir() string {
	dir := DefaultContractsPath
	if c.Contracts != nil && c.Contracts.Dir != "" {
		dir = c.Contracts.Dir
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(c.dir, dir)
	}
	return dir
}

// BaseDir returns the directory that holds the config file.
func (c *CitadelConfig) BaseDir() string {
	return c.dir
}

// Interpolate resolves every ${VAR} and ${VAR:-default} reference in s. It
// returns an error that names an unset variable with no default.
func Interpolate(s string) (string, error) {
	return interpolateString(s)
}

// deferredNodes returns the YAML nodes that Load leaves uninterpolated: the
// contracts.backstage block and the introspect block of each contracts.apis
// entry. A pipeline that runs validate holds no token, so a reference there
// must not fail the load.
func deferredNodes(doc *yaml.Node) map[*yaml.Node]bool {
	skip := map[*yaml.Node]bool{}
	contracts := mappingValue(documentRoot(doc), "contracts")
	if node := mappingValue(contracts, "backstage"); node != nil {
		skip[node] = true
	}
	apis := mappingValue(contracts, "apis")
	if apis == nil || apis.Kind != yaml.SequenceNode {
		return skip
	}
	for _, entry := range apis.Content {
		if node := mappingValue(entry, "introspect"); node != nil {
			skip[node] = true
		}
	}
	return skip
}

// documentRoot returns the top mapping of a parsed YAML document.
func documentRoot(doc *yaml.Node) *yaml.Node {
	if doc != nil && doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		return doc.Content[0]
	}
	return doc
}

// mappingValue returns the value node of key in a mapping node, or nil.
func mappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}
