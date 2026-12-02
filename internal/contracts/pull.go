package contracts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/andersonten/simcitadel/internal/config"
)

const (
	// fetchTimeout bounds one request to a contract source.
	fetchTimeout = 60 * time.Second
	// maxDefinitionBytes bounds the answer of a contract source.
	maxDefinitionBytes = 64 << 20
)

// LockRecord is one entry of contracts.lock.json.
type LockRecord struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Source    string `json:"source"`
	Etag      string `json:"etag"`
	SHA256    string `json:"sha256"`
	FetchedAt string `json:"fetchedAt"`
}

// lockFile is the content of contracts.lock.json.
type lockFile struct {
	Contracts []LockRecord `json:"contracts"`
}

// fetched is one contract definition that a source returned.
type fetched struct {
	api    API
	typ    string
	ext    string
	data   []byte
	etag   string
	source string
}

// Pull fetches the definition of each configured entry, or of each entry that
// only names, and writes it with the lock file into the contract directory. It
// writes a file only after every fetch succeeds. A configuration error or an
// unusable definition is an InvalidError. A source that does not answer,
// answers with an error status, or rejects the token is a SourceError. Pull
// returns the lock records of the entries that it fetched.
func Pull(ctx context.Context, cfg *config.CitadelConfig, only []string) ([]LockRecord, error) {
	settings, err := Resolve(cfg)
	if err != nil {
		return nil, err
	}
	if settings == nil {
		return nil, invalidf("the config has no contracts block")
	}
	selected, err := selectAPIs(settings.APIs, only)
	if err != nil {
		return nil, err
	}
	sources, err := resolveSources(settings, selected)
	if err != nil {
		return nil, err
	}

	client := &http.Client{Timeout: fetchTimeout}
	var results []fetched
	for _, src := range sources {
		f, err := src.fetch(ctx, client)
		if err != nil {
			return nil, err
		}
		if err := checkFetched(ctx, f); err != nil {
			return nil, err
		}
		results = append(results, f)
	}

	previous, err := readLockFile(settings.Dir)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	pulled := make(map[string]LockRecord, len(results))
	var records []LockRecord
	for _, f := range results {
		rec := LockRecord{Name: f.api.Name, Type: f.typ, Source: f.source, Etag: f.etag, SHA256: digest(f.data), FetchedAt: now}
		if old, ok := previous[rec.Name]; ok && old.SHA256 == rec.SHA256 {
			rec.FetchedAt = old.FetchedAt
		}
		pulled[rec.Name] = rec
		records = append(records, rec)
	}
	lock := lockFile{Contracts: []LockRecord{}}
	for _, api := range settings.APIs {
		if rec, ok := pulled[api.Name]; ok {
			lock.Contracts = append(lock.Contracts, rec)
		} else if rec, ok := previous[api.Name]; ok {
			lock.Contracts = append(lock.Contracts, rec)
		}
	}
	sort.Slice(lock.Contracts, func(i, j int) bool { return lock.Contracts[i].Name < lock.Contracts[j].Name })

	if err := writeContracts(settings.Dir, results, lock); err != nil {
		return nil, err
	}
	return records, nil
}

// selectAPIs returns the entries that only names, or every entry when only is
// empty.
func selectAPIs(apis []API, only []string) ([]API, error) {
	if len(only) == 0 {
		return apis, nil
	}
	want := make(map[string]bool, len(only))
	for _, name := range only {
		want[name] = true
	}
	var out []API
	for _, api := range apis {
		if want[api.Name] {
			out = append(out, api)
			delete(want, api.Name)
		}
	}
	for _, name := range only {
		if want[name] {
			return nil, invalidf("--only names %q, which is not an entry of contracts.apis", name)
		}
	}
	return out, nil
}

// source is one entry with its source references resolved.
type source struct {
	api     API
	url     string
	headers map[string]string
	ref     string
}

// resolveSources interpolates the source references of the selected entries.
// It runs before the first request, so a configuration error sends nothing.
func resolveSources(s *Settings, apis []API) ([]source, error) {
	var backstageURL, token string
	var out []source
	for _, api := range apis {
		if api.Backstage == nil {
			src, err := introspectSource(api)
			if err != nil {
				return nil, err
			}
			out = append(out, src)
			continue
		}
		if backstageURL == "" {
			var err error
			if backstageURL, token, err = backstageAccess(s.Backstage); err != nil {
				return nil, err
			}
		}
		ref := api.Backstage
		out = append(out, source{
			api: api,
			url: backstageURL + "/api/catalog/entities/by-name/" +
				url.PathEscape(ref.Kind) + "/" + url.PathEscape(ref.Namespace) + "/" + url.PathEscape(ref.Name),
			headers: map[string]string{"Authorization": "Bearer " + token, "Accept": "application/json"},
			ref:     "backstage:" + ref.String(),
		})
	}
	return out, nil
}

// backstageAccess returns the interpolated Backstage address and token.
func backstageAccess(b *config.BackstageConfig) (string, string, error) {
	if b == nil || b.URL == "" {
		return "", "", invalidf("contracts.backstage.url is required for an entry with a backstage source")
	}
	if b.Token == "" {
		return "", "", invalidf("contracts.backstage.token is required for an entry with a backstage source")
	}
	address, err := config.Interpolate(b.URL)
	if err != nil {
		return "", "", invalidf("contracts.backstage.url: %v", err)
	}
	token, err := config.Interpolate(b.Token)
	if err != nil {
		return "", "", invalidf("contracts.backstage.token: %v", err)
	}
	if address == "" || token == "" {
		return "", "", invalidf("contracts.backstage: url and token must not be empty")
	}
	return strings.TrimRight(address, "/"), token, nil
}

// introspectSource interpolates the address and the headers of an introspect
// entry.
func introspectSource(api API) (source, error) {
	address, err := config.Interpolate(api.Introspect.URL)
	if err != nil {
		return source{}, invalidf("contracts api %q: introspect.url: %v", api.Name, err)
	}
	headers := map[string]string{"Content-Type": "application/json", "Accept": "application/json"}
	for name, value := range api.Introspect.Headers {
		resolved, err := config.Interpolate(value)
		if err != nil {
			return source{}, invalidf("contracts api %q: introspect header %s: %v", api.Name, name, err)
		}
		headers[name] = resolved
	}
	return source{api: api, url: address, headers: headers, ref: "introspect:" + api.Introspect.URL}, nil
}

// fetch sends the request of a source and returns the definition.
func (s source) fetch(ctx context.Context, client *http.Client) (fetched, error) {
	if s.api.Backstage != nil {
		return s.fetchEntity(ctx, client)
	}
	return s.fetchIntrospection(ctx, client)
}

// fetchEntity reads an entity from the Backstage catalog.
func (s source) fetchEntity(ctx context.Context, client *http.Client) (fetched, error) {
	body, err := s.send(ctx, client, http.MethodGet, nil)
	if err != nil {
		return fetched{}, err
	}
	var entity struct {
		Metadata struct {
			Etag string `json:"etag"`
		} `json:"metadata"`
		Spec struct {
			Type       string `json:"type"`
			Definition any    `json:"definition"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(body, &entity); err != nil {
		return fetched{}, &SourceError{Msg: fmt.Sprintf("contract %q: decode the Backstage entity %s: %v", s.api.Name, s.api.Backstage, err)}
	}
	typ := entity.Spec.Type
	if typ != TypeOpenAPI && typ != TypeAsyncAPI && typ != TypeGraphQL {
		return fetched{}, invalidf("contract %q: the entity %s has the unsupported type %q; the legal types are openapi, asyncapi and graphql",
			s.api.Name, s.api.Backstage, typ)
	}
	def, _ := entity.Spec.Definition.(string)
	if strings.TrimSpace(def) == "" {
		return fetched{}, invalidf("contract %q: the entity %s has no spec.definition text", s.api.Name, s.api.Backstage)
	}
	return fetched{api: s.api, typ: typ, ext: definitionExt(typ, def), data: []byte(def), etag: entity.Metadata.Etag, source: s.ref}, nil
}

// definitionExt returns the file extension that keeps the format of a
// definition.
func definitionExt(typ, def string) string {
	if typ == TypeGraphQL {
		return ".graphql"
	}
	if strings.HasPrefix(strings.TrimSpace(def), "{") && json.Valid([]byte(def)) {
		return ".json"
	}
	return ".yaml"
}

// fetchIntrospection sends the introspection query to a gateway and converts
// the result to sorted SDL.
func (s source) fetchIntrospection(ctx context.Context, client *http.Client) (fetched, error) {
	query, err := json.Marshal(map[string]string{"query": introspectionQuery})
	if err != nil {
		return fetched{}, fmt.Errorf("encode the introspection query: %w", err)
	}
	body, err := s.send(ctx, client, http.MethodPost, query)
	if err != nil {
		return fetched{}, err
	}
	sdl, err := introspectionSDL(body)
	if err != nil {
		var se *SourceError
		if errors.As(err, &se) {
			se.Msg = fmt.Sprintf("contract %q: %s", s.api.Name, se.Msg)
			return fetched{}, se
		}
		return fetched{}, invalidf("contract %q: convert the introspection result: %v", s.api.Name, err)
	}
	return fetched{api: s.api, typ: TypeGraphQL, ext: ".graphql", data: sdl, source: s.ref}, nil
}

// send sends one request and returns the body of a 2xx answer.
func (s source) send(ctx context.Context, client *http.Client, method string, body []byte) ([]byte, error) {
	target := s.target()
	req, err := http.NewRequestWithContext(ctx, method, s.url, bytes.NewReader(body))
	if err != nil {
		return nil, invalidf("contract %q: build the request to %s: %v", s.api.Name, target, err)
	}
	for name, value := range s.headers {
		req.Header.Set(name, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, &SourceError{Msg: fmt.Sprintf("contract %q: request %s: %v", s.api.Name, target, err)}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDefinitionBytes+1))
	if err != nil {
		return nil, &SourceError{Msg: fmt.Sprintf("contract %q: read the answer of %s: %v", s.api.Name, target, err)}
	}
	if len(data) > maxDefinitionBytes {
		return nil, &SourceError{Msg: fmt.Sprintf("contract %q: the answer of %s is larger than %d bytes", s.api.Name, target, maxDefinitionBytes)}
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, &SourceError{Msg: fmt.Sprintf("contract %q: %s rejects the token with status %d", s.api.Name, target, resp.StatusCode)}
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, &SourceError{Msg: fmt.Sprintf("contract %q: %s answers with status %d", s.api.Name, target, resp.StatusCode)}
	}
	return data, nil
}

// target names a source in a message. A Backstage entry gives its entity ref.
// An introspect entry gives the address as the config writes it, so a message
// does not show a value that came from the environment.
func (s source) target() string {
	if s.api.Backstage != nil {
		return "backstage entity " + s.api.Backstage.String()
	}
	return "gateway " + s.api.Introspect.URL
}

// checkFetched proves that a definition has its declared type and loads as a
// contract, so a pull never writes a file that validate rejects.
func checkFetched(ctx context.Context, f fetched) error {
	if f.typ != TypeGraphQL {
		got, err := sniffType(f.api.Name+f.ext, f.data)
		if err != nil || got != f.typ {
			return invalidf("contract %q: the definition of %s is not an %s document", f.api.Name, f.source, f.typ)
		}
	}
	_, err := loadContract(ctx, f.api, f.typ, f.data)
	return err
}

// readLockFile returns the records of the current lock file by name. A
// missing lock file gives no record.
func readLockFile(dir string) (map[string]LockRecord, error) {
	path := filepath.Join(dir, lockFileName)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]LockRecord{}, nil
	}
	if err != nil {
		return nil, invalidf("read %s: %v", path, err)
	}
	var lock lockFile
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, invalidf("decode %s: %v", path, err)
	}
	out := make(map[string]LockRecord, len(lock.Contracts))
	for _, rec := range lock.Contracts {
		out[rec.Name] = rec
	}
	return out, nil
}

// digest returns the hex SHA-256 of data.
func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// writeContracts writes every definition and the lock file through temporary
// files, then renames them into place. It then removes the file of another
// format for each fetched entry.
func writeContracts(dir string, results []fetched, lock lockFile) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	lockData, err := json.MarshalIndent(lock, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the lock file: %w", err)
	}
	files := map[string][]byte{lockFileName: append(lockData, '\n')}
	for _, f := range results {
		files[f.api.Name+f.ext] = f.data
	}

	temps := make(map[string]string, len(files))
	cleanup := func() {
		for _, tmp := range temps {
			_ = os.Remove(tmp)
		}
	}
	for name, data := range files {
		tmp, err := writeTemp(dir, name, data)
		if err != nil {
			cleanup()
			return err
		}
		temps[name] = tmp
	}
	names := make([]string, 0, len(temps))
	for name := range temps {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := os.Rename(temps[name], filepath.Join(dir, name)); err != nil {
			cleanup()
			return fmt.Errorf("move %s into place: %w", name, err)
		}
		delete(temps, name)
	}

	for _, f := range results {
		for _, ext := range contractExtensions {
			if ext == f.ext {
				continue
			}
			stale := filepath.Join(dir, f.api.Name+ext)
			if err := os.Remove(stale); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove %s: %w", stale, err)
			}
		}
	}
	return nil
}

// writeTemp writes data to a new temporary file in dir and returns its path.
func writeTemp(dir, name string, data []byte) (string, error) {
	f, err := os.CreateTemp(dir, "."+name+".*.tmp")
	if err != nil {
		return "", fmt.Errorf("create a temporary file for %s: %w", name, err)
	}
	path := f.Name()
	_, werr := f.Write(data)
	cerr := f.Close()
	if err := errors.Join(werr, cerr, os.Chmod(path, 0o644)); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("write %s: %w", name, err)
	}
	return path, nil
}
