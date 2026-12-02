package contracts

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The pack directories that hold no mapping. WireMock resolves bodyFileName
// against filesDirName, and webhooksDirName holds webhook bodies.
const (
	filesDirName    = "__files"
	webhooksDirName = "webhooks"
)

// ParseMappingFile returns the mappings that one WireMock file holds. A file
// holds one mapping or a {"mappings": [...]} wrapper, and WireMock accepts both.
// A file that is not a JSON object is an error, and an empty object holds no
// mapping.
func ParseMappingFile(data []byte) ([]json.RawMessage, error) {
	mappings, _, err := parseMappings(data)
	return mappings, err
}

// parseMappings returns the mappings of one file, and reports whether the file
// uses the wrapper form.
func parseMappings(data []byte) ([]json.RawMessage, bool, error) {
	var wrapper struct {
		Mappings []json.RawMessage `json:"mappings"`
	}
	if err := json.Unmarshal(data, &wrapper); err != nil {
		return nil, false, err
	}
	if len(wrapper.Mappings) > 0 {
		return wrapper.Mappings, true, nil
	}

	// No mappings key, so the file is one mapping. It still has to be a JSON
	// object: a file that parses as an array or a number is not a mapping, and
	// sending it would fail the import with a message about the whole batch
	// rather than about this file.
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, false, err
	}
	if len(object) == 0 {
		return nil, false, nil
	}
	return []json.RawMessage{json.RawMessage(data)}, false, nil
}

// stubRoute is the method and the path of a stub request.
type stubRoute struct {
	method string
	path   string
	// template is true when the path comes from urlPathTemplate.
	template bool
	// pattern holds a urlPattern or a urlPathPattern.
	pattern string
}

// stub is one mapping of the pack.
type stub struct {
	file    string
	pointer string
	doc     stubDoc
}

// stubDoc is the part of a WireMock mapping that the checks read.
type stubDoc struct {
	Request struct {
		Method          string `json:"method"`
		URL             string `json:"url"`
		URLPath         string `json:"urlPath"`
		URLPathTemplate string `json:"urlPathTemplate"`
		URLPattern      string `json:"urlPattern"`
		URLPathPattern  string `json:"urlPathPattern"`
	} `json:"request"`
	Response struct {
		Status       *int            `json:"status"`
		JSONBody     json.RawMessage `json:"jsonBody"`
		Body         *string         `json:"body"`
		BodyFileName string          `json:"bodyFileName"`
	} `json:"response"`
	Metadata struct {
		Citadel struct {
			Contract string `json:"contract"`
		} `json:"citadel"`
	} `json:"metadata"`
}

// readStubs reads every mapping under the pack directory. It skips the
// directories that hold bodies, as the runner pack loader does.
func readStubs(ctx context.Context, dir string) ([]stub, error) {
	var stubs []stub
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if entry.IsDir() {
			if entry.Name() == filesDirName || entry.Name() == webhooksDirName {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read the wiremock stub file %s: %w", path, err)
		}
		mappings, wrapped, err := parseMappings(data)
		if err != nil {
			return fmt.Errorf("parse the wiremock stub file %s: %w", path, err)
		}
		for i, raw := range mappings {
			s := stub{file: path, pointer: "$"}
			if wrapped {
				s.pointer = indexPath("$.mappings", i)
			}
			if err := json.Unmarshal(raw, &s.doc); err != nil {
				return fmt.Errorf("parse the wiremock stub file %s: %w", path, err)
			}
			stubs = append(stubs, s)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return stubs, nil
}

// route returns the method and the path of the stub request.
func (s stub) route() stubRoute {
	r := s.doc.Request
	route := stubRoute{method: strings.ToUpper(r.Method)}
	switch {
	case r.URLPath != "":
		route.path = r.URLPath
	case r.URLPathTemplate != "":
		route.path, route.template = r.URLPathTemplate, true
	case r.URL != "":
		route.path, _, _ = strings.Cut(r.URL, "?")
	case r.URLPattern != "":
		route.pattern = r.URLPattern
	case r.URLPathPattern != "":
		route.pattern = r.URLPathPattern
	}
	return route
}

// status returns the response status, which WireMock defaults to 200.
func (s stub) status() int {
	if s.doc.Response.Status == nil {
		return 200
	}
	return *s.doc.Response.Status
}

// stubBody is a decoded response body and the place it came from.
type stubBody struct {
	value any
	file  string
	path  string
}

// body returns the JSON response body of the stub. It comes from jsonBody,
// from body parsed as JSON, or from bodyFileName under __files. The last result
// is false when the stub has no JSON body.
func (s stub) body(packDir string) (stubBody, bool, error) {
	resp := s.doc.Response
	switch {
	case len(resp.JSONBody) > 0 && string(resp.JSONBody) != "null":
		value, err := decodeJSON(resp.JSONBody)
		if err != nil {
			return stubBody{}, false, err
		}
		return stubBody{value: value, file: s.file, path: s.pointer + ".response.jsonBody"}, true, nil
	case resp.Body != nil:
		value, err := decodeJSON([]byte(*resp.Body))
		if err != nil {
			return stubBody{}, false, nil
		}
		return stubBody{value: value, file: s.file, path: s.pointer + ".response.body"}, true, nil
	case resp.BodyFileName != "":
		path := filepath.Join(packDir, filesDirName, filepath.FromSlash(resp.BodyFileName))
		data, err := os.ReadFile(path)
		if err != nil {
			return stubBody{}, false, fmt.Errorf("read the body file %s of %s: %w", resp.BodyFileName, s.file, err)
		}
		value, err := decodeJSON(data)
		if err != nil {
			return stubBody{}, false, nil
		}
		return stubBody{value: value, file: path, path: "$"}, true, nil
	}
	return stubBody{}, false, nil
}
