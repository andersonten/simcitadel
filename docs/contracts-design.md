# Upstream Contracts: Design

Issue: [#22](https://github.com/andersonten/simcitadel/issues/22). Status: approved by the
maintainer on 2026-12-02. This document extends `docs/sdd.md`. When the feature ships,
`docs/sdd.md` gets a section that points here.

## 1. Problem

A scenario author writes every WireMock stub and every event payload by hand. Nothing checks
them against the contract that the upstream team publishes. A scenario can therefore pass
against a field that the upstream removed last month. RFC section 12 names this risk "contract
drift" and plans two static checks for it. Neither check exists.

The contracts already exist. Teams register their APIs in Backstage as `API` entities of type
`openapi` and `asyncapi`. Backstage holds the GraphQL subgraphs, but not the composed gateway
schema that a GraphQL stub imitates.

## 2. Facts that shape the design

The maintainer supplied these facts, and a read of the real repositories confirmed them.

1. The `consumesApis` and `dependsOn` relations of a component are not reliable. The input is
   an explicit list of API entity refs.
2. Backstage has no service token for continuous integration yet. One developer has a personal
   token. A service token comes later.
3. Backstage holds per-subgraph GraphQL schemas only. Federation composition happens outside
   Backstage. A gateway entity in Backstage is a possible follow-up.
4. The AsyncAPI documents are version 2.4 and 2.6. The channel key is the exchange name. The
   message `name` is the CloudEvents `type`.
5. AsyncAPI documents use `publish` and `subscribe` inconsistently, so the direction carries no
   information.
6. For an STN-010 `public.*` channel, the message payload schema describes the full CloudEvents
   envelope. For a legacy channel, it describes the `data` member only.
7. More than one document lists a legacy exchange such as `Journal.Article`, because each
   publisher lists the exchanges that it writes to.
8. Backstage resolves `$openapi: <url>` and `$asyncapi: <path>`, so the catalog API returns the
   full definition text in `spec.definition`.

## 3. Decisions

| Decision | Choice | Reason |
|--|--|--|
| Contract input | An explicit list in `citadel.yaml` | Fact 1 |
| When the network is used | Only in `citadel contracts pull` | Fact 2. Validation in continuous integration needs no token |
| Contract storage | Pinned files in the repository, with a lock file | A refresh is a reviewed diff, and a run works offline |
| GraphQL source | Introspection of a gateway address | Fact 3. Introspection gives exactly the API that the application sees |
| REST stub to contract | Inferred from the method and the path, with a metadata override | No work for the usual stub |
| A stub or payload with no contract | A coverage warning. `strict: true` makes it exit 2 | A gradual adoption is possible |
| A contract mismatch | Exit 2 | Section 4.4 of the SDD gives exit 2 to invalid input |

## 4. Configuration

A new optional top level block. Unknown keys are an error, as for every other block.

```yaml
contracts:
  dir: ./contracts
  strict: false
  backstage:
    url: https://backstage.example.org
    token: "${BACKSTAGE_TOKEN}"
  apis:
    - name: journal-configuration-api
      backstage: api:default/journal-configuration-api
      pathPrefix: /journal-configuration
    - name: journal-configuration-events
      backstage: api:default/journal-configuration-events
      payloadScope: auto
    - name: gateway
      introspect:
        url: "${GATEWAY_URL}"
        headers:
          Authorization: "Bearer ${GATEWAY_TOKEN}"
      stubPath: /graphql
```

Rules:

- `dir` resolves against the directory of `citadel.yaml`, as every `paths` entry does. The
  default is `./contracts`.
- Each entry of `apis` has a unique `name`. The name is also the file name in `dir`.
- Each entry has exactly one source key: `backstage` or `introspect`. Zero sources or two
  sources is exit 2.
- A `backstage` value is an entity ref of the form `[kind:][namespace/]name`. The kind defaults
  to `api` and the namespace defaults to `default`.
- An entry with a `backstage` source takes its type from `spec.type` of the entity. The legal
  types are `openapi`, `asyncapi` and `graphql`. An entry with an `introspect` source has the
  type `graphql`.
- `pathPrefix` applies to an `openapi` entry only. `payloadScope` applies to an `asyncapi` entry
  only, and its values are `auto`, `envelope` and `data`. `stubPath` applies to a `graphql`
  entry only, and its default is `/graphql`. A key on the wrong type is exit 2.
- `backstage.url` and `backstage.token` are required only when an entry has a `backstage`
  source, and only by `contracts pull`. `validate` never reads them.
- The config loader does not interpolate `contracts.backstage` or an `introspect` block.
  `contracts pull` resolves them. An unset variable is exit 2 there. `validate` and `run`
  therefore need none of these variables.
- The token and the introspection headers follow section 5.3 of the SDD. A literal secret is
  exit 2, and bundle redaction covers them. The literal check applies to a header whose name
  contains `authorization`, `token`, `secret`, `password`, `key` or `cookie`.
- A `name` starts with a letter or a digit and holds only letters, digits, `.`, `_` and `-`.
  The name `contracts.lock` is reserved.

The follow-up "gateway in Backstage" changes the `gateway` entry from `introspect` to
`backstage`. No validator changes.

## 5. `citadel contracts pull`

```
citadel contracts pull [--config <path>] [--only <name>]...
```

For each entry, or for each entry that `--only` names:

1. A `backstage` source sends `GET {backstage.url}/api/catalog/entities/by-name/{kind}/{namespace}/{name}`
   with `Authorization: Bearer <token>`. It reads `spec.type`, `spec.definition` and
   `metadata.etag`.
2. An `introspect` source sends the standard introspection query to the address, with the
   configured headers. It converts the result to SDL and sorts the definitions, so that a
   refresh with no change gives no diff.
3. The command writes the definition to `{dir}/{name}.graphql`, `{dir}/{name}.yaml` or
   `{dir}/{name}.json`. A YAML or JSON definition keeps its format.
4. The command writes `{dir}/contracts.lock.json`. It holds one record per entry, sorted by
   name: `name`, `type`, `source`, `etag`, `sha256` and `fetchedAt`.

The lock file is a JSON object with one `contracts` array. The `source` of a Backstage entry is
`backstage:` and the full entity ref. The `source` of an introspect entry is `introspect:` and
the address as the config writes it, so the committed file holds no value from the environment.
An introspect entry has an empty `etag`. A record keeps its `fetchedAt` when the `sha256` does
not change, so a refresh with no change gives no diff. With `--only`, the other records stay as
they were.

Before it writes, the command proves that each definition has the type that Backstage declares
and loads as a contract. A pull therefore never writes a file that `validate` rejects. When
the format of an entry changes, for example from YAML to JSON, the command removes the old
file.

The command writes a file only after every fetch succeeds, so a failed pull leaves the
directory as it was.

Exit codes: 0 on success, 2 for a configuration error, 3 when a source does not answer, answers
with an error status, or rejects the token. An entity of an unsupported type is exit 2. A
definition that does not load is exit 2. A failure to write a file is exit 6.

## 6. Validation

`citadel validate` and phase 2 of `citadel run` run the contract checks when the configuration
has a `contracts` block. The checks read only `dir`. A configured entry with no file in `dir`
is exit 2, and the message tells the user to run `citadel contracts pull`.

Each finding carries the file, a JSON path, the rule, and the contract name. For example:

```
wiremock/mappings/article-review-article.json $.response.jsonBody.data.articleReview_article.articleType.maxReviewers: field is absent from type ArticleReview_ArticleType. An alias is not supported. (contract gateway)
```

The file is relative to the directory of `citadel.yaml`. A finding in a `bodyFileName` body
names the file under `__files`, and its path starts at `$`. A finding in a payload file names
the payload file. A finding in an inline `data` payload names the scenario file, and its path
starts at the step, for example `$.steps[0].data`. `validate` prints a coverage warning as a
`WARN` line. In JSON output, each result is a `validate.contract` event.

A stub whose `metadata.citadel.contract` is `none` gets no contract check.

### 6.1 GraphQL stubs

A GraphQL stub is a mapping whose request path equals the `stubPath` of a `graphql` entry. The
request path is `urlPath` or `url` without a query string. The response body comes from
`jsonBody`, from `body` parsed as JSON, or from `bodyFileName` under `__files`.

The stub does not hold the query, so the check walks the response and not an operation:

1. The root is `data`. Each top level field must exist on `Query`, or on `Mutation` when it is
   absent from `Query`.
2. Each member of an object must be a field of the current type. A missing field produces the
   message "field is absent from type T. An alias is not supported." A stub that needs an alias
   uses `metadata.citadel.contract: none`.
3. `__typename` must equal the current type, or a possible type of the interface or union.
   When the current type is abstract, the walk continues with the type that `__typename` names.
   An abstract type with no `__typename` checks only the fields that every possible type has.
4. A null value on a non-null field is a finding. A list must be a JSON array, and an object
   must be a JSON object.
5. `Int` takes an integer within 32 bits. `Float` takes a number. `String` takes a string.
   `Boolean` takes a boolean. `ID` takes a string or an integer. An enum takes one of its
   values. A custom scalar takes any value.
6. An `errors` member is legal and gets no check.

The check cannot find a non-null field that the stub leaves out, because only the query names
the selected fields. The design accepts this limit. A query-aware check is a follow-up.

### 6.2 Event payloads

The check covers each `event/publish` step of each scenario. The payload is the file in
`dataFile`, or the inline `data`.

1. The check renders the payload with the `variables` of the scenario. A value that comes from
   a `ref:` binding, or from a template function that has no value at validation time, gets a
   placeholder. The check skips the type rule for a placeholder value.
2. The exchange of the step must equal a channel key. The `type` member of the payload must
   equal the `name` of a message on that channel. When the message has no `name`, the check
   uses `messageId`, then `title`. When the channel has one message, the check uses that
   message.
3. The scope is the full payload when `payloadScope` is `envelope`, and the `data` member when
   it is `data`. With `auto`, the scope is the full payload when the schema declares a
   `specversion` or a `data` property, and the `data` member when it does not.
4. The schema compiles as JSON Schema draft-07 against the whole document, so a `$ref` to
   `#/components/schemas/...` resolves.
5. When more than one contract lists the message, the payload passes when one contract accepts
   it. A failure lists the result of every candidate.

An AsyncAPI document with a version other than 2.x is exit 2 with the message "unsupported
AsyncAPI version". The direction keys `publish` and `subscribe` carry no meaning for the check.

### 6.3 REST stubs

A REST stub is a mapping that is not a GraphQL stub.

1. The check reads the method and the path from `urlPath`, `urlPathTemplate` or `url`. A
   `urlPattern` or `urlPathPattern` stub cannot map to an operation by inference. It needs
   `metadata.citadel.contract`, or it is a coverage warning.
2. For each `openapi` entry, the check removes the `pathPrefix` and matches the rest against the
   path templates of the document. A literal segment matches the same literal. A template
   segment such as `{id}` matches any one segment. A `urlPathTemplate` segment matches a
   template segment of the document.
3. A match in exactly one document selects that document. A match in two or more documents is a
   finding that asks for `metadata.citadel.contract: <name>`. `metadata.citadel.contract`
   overrides the inference.
4. The response status must be a declared response of the operation, or the operation must
   declare `default`.
5. A JSON response body must match the schema of the declared response for
   `application/json`. A response with no JSON body gets no body check.

The loader converts a Swagger 2.0 document to OpenAPI 3 before the check.

### 6.4 Coverage warnings

A stub or payload that matches no contract is a coverage warning. `validate` prints each
warning and exits 0, unless a finding exists. With `strict: true`, a coverage warning is exit 2.

## 7. Code

```
internal/contracts/
  config.go      the contracts block, resolved and checked
  pull.go        the Backstage and introspection sources, the atomic write, the lock file
  graphql.go     schema load and the response walk of section 6.1
  asyncapi.go    document load, message lookup and the payload check of section 6.2
  openapi.go     document load, path matching and the response check of section 6.3
  stubs.go       WireMock mapping read, shared with the runner pack loader where it can be
  validate.go    runs every check and returns findings and coverage warnings
  introspection.go  the introspection query and its conversion to SDL
```

`cmd/citadel` gains the `contracts pull` subcommand. `validate` and phase 2 of `run` call
`contracts.Validate`.

New dependencies, each justified in the pull request:

- `github.com/vektah/gqlparser/v2` parses SDL and builds a schema. It also formats SDL for the
  pull.
- `github.com/getkin/kin-openapi` loads OpenAPI 3, converts Swagger 2.0, and validates a value
  against a schema.
- `github.com/santhosh-tekuri/jsonschema/v6` compiles the AsyncAPI payload schemas as JSON
  Schema draft-07.

## 8. Tests

- Unit tests per validator, with small fixture contracts under `internal/contracts/testdata`:
  an AsyncAPI 2.6 document with an envelope channel and a legacy channel, an OpenAPI 3.0
  document, a Swagger 2.0 document, and a GraphQL SDL with an interface, a union and an enum.
- One failing case per rule in section 6, and one passing case per format.
- `httptest` servers stand in for Backstage and for a GraphQL gateway. A test proves that a
  failed fetch writes no file.
- The reference pack gets a trimmed contract set for its payload and its stub, so that
  `citadel validate examples/reference` proves the checks on the shipped content.

## 9. Follow-up issues

1. `citadel contracts scaffold`: generate starting stubs and payloads from the examples in the
   definitions.
2. `contracts pull --component <ref>`: follow `consumesApis` and `dependsOn` when the relations
   are reliable.
3. Model the gateway and its composed schema in Backstage, then change the `gateway` entry to a
   `backstage` source.
4. Validate captured outbound events against the AsyncAPI document of the application at the
   end of a run.
5. A query-aware GraphQL check, when a stub carries its query or the application publishes its
   operations.
6. AsyncAPI 3 support.

## 10. Changes made during the implementation

The implementation follows sections 4 to 8. The code showed gaps in some rules, so these
changes fill them. Each change is the smallest rule that the code needs.

1. Config loading. SDD section 5.2 makes an unset variable fatal at load. A pipeline has no
   `GATEWAY_URL` or `BACKSTAGE_TOKEN`, so `validate` failed before any check. The loader now
   keeps `contracts.backstage` and each `introspect` block as written. SDD section 5.2 rule 6
   records the exception.
2. The finding example of section 6 now carries the full message of rule 2 in section 6.1.
3. Section 6.1 does not cover two `graphql` entries with the same `stubPath`. A stub that both
   match is a finding that asks for `metadata.citadel.contract`, as in section 6.3.
4. Section 6.3 does not cover a bad override. An override that names no `openapi` entry is a
   finding. An override whose contract has no matching path is a finding.
5. Section 6.3 does not cover a stub with no method or with `ANY`. No operation is known, so
   the stub is a coverage warning. A stub with no request path is also a coverage warning.
6. Section 6.2 does not cover a payload with no `type` member on a channel with two or more
   messages. That payload is a finding at `$.type`.
7. Section 6.2 rule 1 now also gives a placeholder to a template value that names no scenario
   variable. That value comes from a binding, for example `{{ .submitted.body.id }}`. A step
   whose exchange or `dataFile` holds a placeholder gets no check.
8. Section 5 now specifies the lock file shape, the `source` text, the kept `fetchedAt`, the
   type and load check before a write, and the removal of a file of the old format.
9. Section 7 gains `introspection.go`, because the conversion to SDL is larger than the rest of
   `pull.go`. gqlparser has no converter from an introspection result to SDL.
10. A Swagger `basePath` and an OpenAPI `servers` entry have no effect. `pathPrefix` is the
    only prefix that the check removes.
