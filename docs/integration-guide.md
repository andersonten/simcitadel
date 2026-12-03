# Integration guide

This guide shows how to add Citadel simulation content to an application
repository so that the team can run repeatable scenario workflows against their
own service.

Citadel is a platform. This repository ships the CLI, the sidecars, and the
container images. Each application team owns its own simulation content: the
scenarios, the event payloads, the WireMock stubs, the SQL files, and the
configuration that ties them together.

## Prerequisites

| Tool    | Version | Purpose                                     |
|---------|---------|---------------------------------------------|
| Go      | 1.26.2+ | Build the CLI (or use a published binary)   |
| Docker  | 24+     | Run the compose stack                       |
| Make    | any     | Optional, for convenience targets           |
| citadel | latest  | The CLI binary, from the release page       |

The team does not need to clone or build the SimCitadel platform repository
unless it wants to modify the tooling itself. The published container images and
the released CLI binary are enough. Install the CLI from the
[latest release](https://github.com/andersonten/simcitadel/releases/latest), or
with `go install github.com/andersonten/simcitadel/cmd/citadel@latest`.

## Directory structure

Add a `simulation/` directory at the root of the application repository. The
internal layout mirrors the reference pack in `examples/reference/`:

```text
my-service/
├── src/                        ← existing application source
├── simulation/
│   ├── citadel.yaml            configuration file (one per environment)
│   ├── citadel.local.yaml      optional override for local-only values
│   ├── scenarios/
│   │   ├── happy-path.yaml
│   │   └── overdue-reminder.yaml
│   ├── payloads/
│   │   ├── article-submitted.v1.0.0.json
│   │   └── editor-invitation-accepted.v1.0.0.json
│   ├── sql/
│   │   ├── seed-article.sql
│   │   └── outbox-pending-count.sql
│   ├── queries/
│   │   └── article-stage.graphql
│   ├── contracts/
│   │   ├── contracts.lock.json
│   │   └── gateway.graphql
│   └── wiremock/
│       ├── mappings/
│       │   ├── article-review-article.json
│       │   └── taxonomy-journal.json
│       └── __files/
│           └── (response body files, if WireMock bodyFileName is used)
├── docker-compose.citadel.yml  compose file for the simulation stack
└── .env.example                environment variable defaults
```

### What each directory holds

| Directory              | Content                                             |
|------------------------|-----------------------------------------------------|
| `simulation/scenarios` | YAML scenario files that define steps and assertions |
| `simulation/payloads`  | CloudEvents JSON templates, one per event version   |
| `simulation/sql`       | SQL files for `sql/exec` and `sql/query` steps      |
| `simulation/queries`   | GraphQL query files for `app/graphql` steps         |
| `simulation/wiremock`  | WireMock mappings and response body files           |
| `simulation/contracts` | Pinned upstream contracts and `contracts.lock.json` |

Pin each payload file to the upstream event version it represents. Use the
naming pattern `{event-name}.{version}.json`, for example
`article-submitted.v1.0.0.json`. A new upstream version gets a new file. Do not
overwrite the old one.

## Configuration file

The `citadel.yaml` file holds every connection target, capture binding, and
default value. It lives inside `simulation/` so that the `paths` block can use
relative references. Environment variable references use `${VAR}` syntax and
resolve at load time.

```yaml
version: 1
environment:
  name: local
  # The run resets the environment. Set this key only in a test environment.
  allowReset: true

targets:
  wiremock:
    url: "${WIREMOCK_URL}"
    adminUrl: "${WIREMOCK_ADMIN_URL}"
  # The bearer tokens are optional. An empty value sends no token.
  event-trigger:
    url: "${EVENT_TRIGGER_URL}"
    token: "${EVENT_TRIGGER_TOKEN:-}"
  event-capture:
    url: "${EVENT_CAPTURE_URL}"
    token: "${EVENT_CAPTURE_TOKEN:-}"
  rabbitmq:
    amqpUrl: "${RABBITMQ_AMQP_URL}"
    managementUrl: "${RABBITMQ_MANAGEMENT_URL}"
  app:
    url: "${APP_URL}"
    graphqlPath: /graphql
    readinessPath: /healthz
  app-db:
    driver: postgres
    dsn: "${APP_DB_DSN}"
    inbox:
      table: inbox
      messageIdColumn: message_id

# Capture bindings declare which exchanges the capture service monitors.
# Use "declare: own" when Citadel must declare the exchange itself.
capture:
  exchanges:
    - name: public.my-service.DomainEvent.v1
      declare: own

defaults:
  awaitTimeout: 30s
  awaitInterval: 500ms
  quietPeriod: 2s
  publishBudget: 100
  appReadyTimeout: 30s
  resetSettle: 2s

# Relative paths resolve against the directory that holds citadel.yaml.
paths:
  scenarios: scenarios
  payloads: payloads
  sql: sql
  queries: queries
  wiremock: wiremock
```

Never commit real credentials. Use placeholder values and `${VAR}` references
that resolve from the environment.

## Compose stack

The application repository needs a compose file that starts the simulation
infrastructure beside the application. Use the images published by the
SimCitadel platform:

```yaml
# docker-compose.citadel.yml
services:
  rabbitmq:
    image: rabbitmq:3.13-management-alpine
    ports:
      - "5672:5672"
      - "15672:15672"
    environment:
      RABBITMQ_DEFAULT_USER: citadel
      RABBITMQ_DEFAULT_PASS: citadel
    healthcheck:
      test: rabbitmq-diagnostics -q check_running
      interval: 5s
      timeout: 5s
      retries: 10

  # The server starts empty. citadel run imports the pack over the admin API at
  # the start of every run, so the stubs need no volume mount here.
  wiremock:
    image: wiremock/wiremock:3.12.1
    ports:
      - "9090:8080"
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:8080/__admin/health"]
      interval: 5s
      timeout: 5s
      retries: 5

  event-trigger:
    image: ghcr.io/andersonten/event-trigger:0.1.0  # pin to a release tag
    ports:
      - "8081:8081"
    environment:
      AMQP_URL: amqp://citadel:citadel@rabbitmq:5672/
    depends_on:
      rabbitmq:
        condition: service_healthy

  event-capture:
    image: ghcr.io/andersonten/event-capture:0.1.0  # pin to a release tag
    ports:
      - "8082:8082"
    environment:
      AMQP_URL: amqp://citadel:citadel@rabbitmq:5672/
    depends_on:
      rabbitmq:
        condition: service_healthy

  app-db:
    image: postgres:16-alpine
    ports:
      - "5432:5432"
    environment:
      POSTGRES_USER: citadel
      POSTGRES_PASSWORD: citadel
      POSTGRES_DB: citadel
    healthcheck:
      test: pg_isready -U citadel
      interval: 5s
      timeout: 5s
      retries: 5

  # The markers of the reset guard. The name must equal environment.name.
  rabbitmq-init:
    image: curlimages/curl:8.12.1
    restart: "no"
    command:
      - -sf
      - -u
      - citadel:citadel
      - -X
      - PUT
      - http://rabbitmq:15672/api/exchanges/%2F/citadel.environment.local
      - -H
      - "Content-Type: application/json"
      - -d
      - '{"type":"fanout","durable":true}'
    depends_on:
      rabbitmq:
        condition: service_healthy

  app-db-init:
    image: postgres:16-alpine
    restart: "no"
    environment:
      PGHOST: app-db
      PGUSER: citadel
      PGPASSWORD: citadel
      PGDATABASE: citadel
    command:
      - psql
      - -v
      - ON_ERROR_STOP=1
      - -c
      - CREATE TABLE IF NOT EXISTS citadel_environment (name text PRIMARY KEY);
      - -c
      - INSERT INTO citadel_environment (name) VALUES ('local') ON CONFLICT DO NOTHING;
    depends_on:
      app-db:
        condition: service_healthy

  app:
    build: .
    ports:
      - "5000:5000"
    environment:
      DATABASE_URL: postgres://citadel:citadel@app-db:5432/citadel?sslmode=disable
      RABBITMQ_URL: amqp://citadel:citadel@rabbitmq:5672/
      WIREMOCK_URL: http://wiremock:8080
    depends_on:
      app-db:
        condition: service_healthy
      rabbitmq:
        condition: service_healthy
      wiremock:
        condition: service_healthy
```

Adjust the `app` service to match the application's own Dockerfile, port, and
environment variables. Pin every SimCitadel image to a release tag instead of
`latest`.

### Reset guard

Every run resets the broker queues and the tables of `reset.truncate`. Citadel
refuses the run with exit 2 until the environment passes four checks:

1. `environment.allowReset: true` is in `citadel.yaml`.
2. No token of `environment.name` is `prod`, `production` or `live`. Citadel
   splits the name on `-`, `_` and `.`, without regard to case.
3. The vhost holds the exchange `citadel.environment.<name>`. The
   `rabbitmq-init` service above declares it.
4. The table `citadel_environment` holds a row with the environment name. The
   `app-db-init` service above creates it. Citadel checks it only when a
   scenario has a `reset.truncate` list.

Use the same name in `environment.name` and in both init services. With a
custom `environment.namePrefix`, the exchange is
`<namePrefix>environment.<name>`. If the name of a test environment contains a
denied token, rename it. If you cannot rename it, pass
`--i-know-this-is-not-prod` to `citadel run`. The flag overrides the denylist
only. `docs/sdd.md` section 4.9 gives the SQL Server form of the marker table.

## Environment variables

Create a `.env.example` in the application repository with the host-side
addresses that `citadel.yaml` references. These point at the compose stack from
the developer's machine:

```bash
RABBITMQ_AMQP_URL=amqp://citadel:citadel@127.0.0.1:5672/
RABBITMQ_MANAGEMENT_URL=http://citadel:citadel@127.0.0.1:15672
WIREMOCK_URL=http://127.0.0.1:9090
WIREMOCK_ADMIN_URL=http://127.0.0.1:9090/__admin
EVENT_TRIGGER_URL=http://127.0.0.1:8081
EVENT_CAPTURE_URL=http://127.0.0.1:8082
APP_URL=http://127.0.0.1:5000
APP_DB_DSN=postgres://citadel:citadel@127.0.0.1:5432/citadel?sslmode=disable
# Optional. Set both to turn on the sidecar bearer tokens in compose.
EVENT_TRIGGER_TOKEN=
EVENT_CAPTURE_TOKEN=
```

Copy the file to `.env` and source it before a run. The compose stack and the
CLI read the same two token variables, so one value turns on the token for
both sides.

## Writing a scenario

A scenario file has four sections: metadata, variables, steps, and assertions.
Steps drive the environment. Assertions verify the outcome after all steps pass.

```yaml
name: order-created-happy-path
description: >
  Publish an Order.Created event and assert the application processes it,
  stores the order, and emits a downstream notification.

variables:
  orderId: "12345"
  customerId: "cust-001"

steps:
  - name: set-wiremock-state
    type: wiremock/set-state
    scenarioName: OrderLifecycle
    state: OrderCreated

  - name: publish-order-created
    type: event/publish
    exchange: public.orders.Order.v1
    routingKey: order-created
    dataFile: order-created.v1.0.0.json
    as: created

  - name: await-order-stored
    type: await
    target: app
    graphql:
      query: |
        query Order($id: String!) {
          order(id: $id) { id status }
        }
      variables:
        id: "{{ .orderId }}"
    expect:
      jsonPath: "$.data.order.status"
      equals: "Received"
    retry:
      until: pass
      timeout: 10s
      interval: 500ms

assertions:
  - name: downstream-notification-emitted
    type: event/captured
    captured:
      exchange: public.my-service.Notification.v1
      eventType: OrderReceived
    expect:
      countAtLeast: 1

  - name: inbox-row-recorded
    type: inbox/assert
    target: app-db
    where:
      messageId: "{{ .created.id }}"
    expect:
      rows: 1
      notNull: [processed_at]
```

### Key conventions

- **Reference external files.** Use `dataFile` for payloads, `file` for SQL, and
  `queryFile` for GraphQL. Do not inline large content.
- **Pin payload versions.** Name each payload file after its upstream event
  version. A new version gets a new file.
- **Use Go templates.** Variables declared in the `variables` block and step
  outputs (through `as`) are available in `{{ .varName }}` syntax.
- **Poll, do not sleep.** Use `retry` with `until: pass` instead of a `wait`
  step. The scenario proceeds the moment the condition holds.
- **Assert on application state.** Read the application's own data, not the
  mock. This catches bugs that a mock assertion would mask.

## Running a scenario

```bash
# 1. Start the stack
docker compose -f docker-compose.citadel.yml up -d --wait

# 2. Export the environment
cp .env.example .env   # first time only
set -a && source .env && set +a

# 3. Run the doctor check
citadel doctor -config simulation/citadel.yaml

# 4. Run a scenario
citadel run -config simulation/citadel.yaml \
  simulation/scenarios/order-created-happy-path.yaml

# 5. Stop the stack
docker compose -f docker-compose.citadel.yml down -v
```

`citadel doctor` checks that every target in the configuration is reachable and
configured. Run it once after the stack starts to catch connection problems
before a scenario run.

Exit code 0 from `citadel run` means every step passed and every assertion held.

## WireMock stubs

WireMock mappings use standard WireMock JSON format. Use `scenarioName` and
`requiredScenarioState` to make stubs stateful. Keep the state names equal to
the event names for readability.

```json
{
  "scenarioName": "OrderLifecycle",
  "requiredScenarioState": "OrderCreated",
  "request": {
    "method": "POST",
    "urlPath": "/graphql",
    "bodyPatterns": [
      { "contains": "order" }
    ]
  },
  "response": {
    "status": 200,
    "headers": { "Content-Type": "application/json" },
    "jsonBody": {
      "data": {
        "order": {
          "id": 12345,
          "status": "Created"
        }
      }
    }
  }
}
```

`citadel run` imports the whole pack over the WireMock admin API once per run,
before the first scenario. It reads the directory that `paths.wiremock` names,
uploads every mapping and every `__files` body, and removes a mapping that no
file holds. A stub therefore exists only because a file in the repository
declares it, and the same mechanism works against a local container and a
cluster. The `wiremock/set-state` step advances the scenario state during a run,
and the reset between scenarios returns every scenario to its start state
without touching the mappings.

## Upstream contracts

A stub or a payload that the upstream service no longer accepts makes a passing
run meaningless. The `contracts` block lets Citadel check each stub and each
published payload against the contract of the upstream service.
`docs/contracts-design.md` gives every rule.

### Add the contracts

List each upstream API in `citadel.yaml`. The `name` is also the file name in
`contracts.dir`.

```yaml
contracts:
  dir: ./contracts
  strict: false
  backstage:
    url: "${BACKSTAGE_URL}"
    token: "${BACKSTAGE_TOKEN}"
  apis:
    - name: journal-configuration-api
      backstage: api:default/journal-configuration-api
      pathPrefix: /journal-configuration
    - name: journal-article-events
      backstage: api:default/journal-article-events
    - name: gateway
      introspect:
        url: "${GATEWAY_URL}"
        headers:
          Authorization: "Bearer ${GATEWAY_TOKEN}"
```

1. Use a `backstage` entry for an OpenAPI or AsyncAPI document in the Backstage
   catalog. The value is the entity ref of the API.
2. Use an `introspect` entry for the GraphQL gateway. Backstage holds only the
   schema of each subgraph, and the application sees the composed schema.
3. Set `pathPrefix` when the stubs add a prefix that the OpenAPI paths do not
   hold.
4. Write each token and each credential header as a `${VAR}` reference.
   `citadel validate` rejects a literal value.

A stub that needs no check, for example a stub that uses a GraphQL alias, sets
`metadata.citadel.contract: none`. A `urlPattern` stub, or a stub that two
OpenAPI contracts match, names its contract with
`metadata.citadel.contract: <name>`.

### Pull the contracts

A developer pulls the contracts with a personal token. Backstage has no service
token for a pipeline yet.

```bash
export BACKSTAGE_URL=https://backstage.example.org
export BACKSTAGE_TOKEN=<your personal token>
export GATEWAY_URL=https://gateway.example.org/graphql
export GATEWAY_TOKEN=<a gateway token>

citadel contracts pull --config simulation/citadel.yaml
citadel contracts pull --config simulation/citadel.yaml --only gateway
git add simulation/contracts
git commit -m "chore: refresh the upstream contracts"
```

The command writes a file only after every fetch succeeds. A failed pull leaves
`contracts.dir` as it was. It exits 3 when a source does not answer or rejects
the token. Review the diff of the contract files before you commit them. A
change there shows what the upstream service changed.

### Validate in the pipeline

`citadel validate` and `citadel run` read only the committed files in
`contracts.dir`. They need no network access and no token, so the pipeline does
not set `BACKSTAGE_TOKEN`, `GATEWAY_URL` or `GATEWAY_TOKEN`.

```bash
citadel validate --config simulation/citadel.yaml simulation/scenarios
```

A stub or a payload that breaks its contract is exit 2. The output names the
file, the JSON path, the rule, and the contract. A stub or a payload that no
contract covers is a `WARN` line and exit 0. Set `strict: true` when the team
wants every stub and every payload covered.

## Kubernetes deployment

For in-cluster development, the SimCitadel Helm chart deploys the sidecars
beside the application in a namespace. The configuration file gains a
`kubernetes` block:

```yaml
kubernetes:
  context: my-cluster
  namespace: citadel-dev
  portForwards:
    - service: wiremock
      localPort: 9090
      remotePort: 8080
    - service: event-trigger
      localPort: 8081
      remotePort: 8081
```

Run `citadel forward` to open the tunnels before a scenario run. The same
scenarios, payloads, and stubs work in both local and cluster environments.

### Tokens and network policy

The chart puts a bearer token on each sidecar. With no value, it generates a
random token into a Secret and keeps it across upgrades. Read the tokens into
the variables that `citadel.yaml` references:

```bash
export EVENT_TRIGGER_TOKEN=$(kubectl get secret <release>-event-trigger-token \
  -n <namespace> -o jsonpath='{.data.token}' | base64 -d)
export EVENT_CAPTURE_TOKEN=$(kubectl get secret <release>-event-capture-token \
  -n <namespace> -o jsonpath='{.data.token}' | base64 -d)
```

To supply your own value, set `eventTrigger.auth.token`, or set
`eventTrigger.auth.existingSecret` and `eventTrigger.auth.existingSecretKey`.
The `eventCapture.auth` values work the same way. Restart the sidecar pods
after a change of the token.

A NetworkPolicy admits ingress to each sidecar only from pods with the label
`citadel.io/client: "true"`. Put this label on a pod that runs `citadel`. The
app calls neither sidecar, so it needs no label. Put the label also on a
WireMock that the platform owns, because the closed-loop webhook calls the
trigger. `networkPolicy.clientLabels` changes the label, and
`networkPolicy.enabled: false` removes the policies.

`kubectl port-forward` reaches the pod through the kubelet, and the policy does
not apply to it. `citadel forward` and every command that uses its tunnels
therefore need no label.

The CLI adds the trigger token to each WireMock webhook that calls `/publish`
or `/publish-sequence`. The token is then part of the WireMock mappings, and
any client of the WireMock admin API can read it. Run `citadel doctor` to
prove that both sides hold the same token.

### A broker that other environments share

Before every run, the reset purges the queues of the environment. Give each
environment its own broker or its own vhost, so a reset cannot touch the
queues of another team. The path of `amqpUrl` names the vhost:

```yaml
targets:
  rabbitmq:
    amqpUrl: "amqp://${RABBITMQ_USER}:${RABBITMQ_PASSWORD}@rabbitmq:5672/team-a"
```

Set the same vhost in the chart with `--set rabbitmq.vhost=team-a`.

If two environments must share one vhost, give each one its own name prefix
and its own queue prefix:

```yaml
environment:
  name: team-a
  namePrefix: team-a.citadel.
  allowReset: true
reset:
  queuePrefix: team-a.
```

The name prefix keeps the lock, the unroutable queue, and the spy queues of
each environment apart. The queue prefix limits the purge to the queues of the
application with that prefix and the Citadel queues of the environment.

Set these chart values to the same names:

- `environment.namePrefix` must equal `environment.namePrefix` in
  `citadel.yaml`.
- `environment.name` must equal `environment.name` in `citadel.yaml`. The
  chart creates the reset guard markers under this name, and the default is
  the release name.
- `aePolicy.name` must be different for each environment.
- `aePolicy.pattern` must match only the exchanges of the environment, for
  example `^(public|private)\.team-a\.`.

Run `citadel doctor` before the first run. It lists the queues that the reset
purges and the queues that keep their messages.

### Sidecars only

A platform can give each environment its own broker, WireMock and database.
In that case, install only the event trigger and the event capture beside the
app. Citadel then drives the same services as the app.

Put the AMQP URL of the broker in a Secret. The path of the URL names the
vhost:

```bash
kubectl create secret generic team-a-broker \
  --from-literal=amqp-url='amqp://citadel:secret@rabbitmq.platform.svc:5672/team-a' \
  --from-literal=username=citadel \
  --from-literal=password=secret
```

Install the chart with the three services disabled:

```yaml
# values-sidecars.yaml
rabbitmq:
  enabled: false
  existingSecret: team-a-broker
  existingSecretKey: amqp-url
  vhost: team-a
  managementUrl: http://rabbitmq.platform.svc:15672
wiremock:
  enabled: false
appDb:
  enabled: false
```

```bash
helm install team-a deploy/helm/citadel-stack -f values-sidecars.yaml
```

The hook Job declares the unroutable exchange and queue, the reset guard
marker exchange and the alternate-exchange policy. It reads the management
user and password from the keys `username` and `password` of the same Secret.
Set `rabbitmq.managementSecret` to read them from another Secret. The user
needs the `management` and `policymaker` tags and full permissions on the
vhost. The vhost must exist, because the Job does not create it.

If the platform applies the topology itself, set `aePolicy.enabled: false`. The
chart then renders no Job and needs no `managementUrl`.

The chart creates no `citadel_environment` table in a database that it does
not own. Run the SQL of section 4.9 of `docs/sdd.md` one time in the app
database.

Point `targets.wiremock`, `targets.rabbitmq` and `targets.app-db` in the
cluster `citadel.yaml` at the services of the platform. Then run
`citadel doctor`.

### Outbox events in a cluster

Set `debezium.enabled: true` to deploy Debezium Server. It reads the outbox
table of the app database and publishes each row to the broker. With the
chart database and the chart broker, Debezium needs no other value.

For a database or a broker of the platform, give the host and a Secret that
holds the keys `username` and `password`:

```yaml
debezium:
  enabled: true
  database:
    host: postgres.platform.svc
    name: publishing
    existingSecret: team-a-db-replication
  broker:
    host: rabbitmq.platform.svc
    existingSecret: team-a-broker
```

The database must meet these requirements:

1. Set `wal_level=logical` on the server. A restart is necessary.
2. Give the role the `REPLICATION` attribute with
   `ALTER ROLE <role> WITH REPLICATION`. A managed Postgres can need its own
   grant, for example `rds_replication`.
3. Make the role the owner of the outbox table, so Debezium can create the
   publication. A DBA can also create it in advance with
   `CREATE PUBLICATION dbz_publication FOR TABLE public.outbox`.

Debezium creates the slot `pe_outbox_slot` at start. Drop the slot when the
environment goes away. An orphaned slot holds the WAL, and the WAL then grows
without limit:

```sql
SELECT pg_drop_replication_slot('pe_outbox_slot');
```

Add `targets.debezium-outbox` to the cluster `citadel.yaml`, then run
`citadel doctor`. Doctor names the level, the role or the slot that is
missing.

Debezium exits while the outbox table does not exist. An init container of the
chart therefore polls until the application creates the table. Set
`debezium.waitForTable.table` when the outbox table has another name. Until the
table exists, the Debezium pod is not ready. A `helm install --wait` before the
application exists therefore does not end. Install the application first, or
install the chart without `--wait`.

## Run in CI

The image `ghcr.io/andersonten/citadel` holds the CLI. It runs as a non-root
user and holds no shell. A pipeline can run the scenarios in two ways.

### Inside the cluster with helm test

The chart holds an optional test pod. It runs `citadel run` beside the
application and reaches every service by its service name, so it needs no
port-forward. The exit code of `citadel` is the result of the pod, and
`helm test` fails on any code other than 0.

Put the pack into ConfigMaps. A ConfigMap holds no directory, so create one
ConfigMap for each directory:

```bash
kubectl create configmap team-a-config --from-file=citadel.yaml=simulation/citadel.yaml
kubectl create configmap team-a-scenarios --from-file=simulation/scenarios
kubectl create configmap team-a-payloads --from-file=simulation/payloads
kubectl create configmap team-a-wiremock --from-file=simulation/wiremock/mappings
```

Enable the test pod and list the scenarios:

```yaml
citadelTest:
  enabled: true
  config:
    configMap: team-a-config
  pack:
    - configMap: team-a-scenarios
      path: scenarios
    - configMap: team-a-payloads
      path: payloads
    - configMap: team-a-wiremock
      path: wiremock/mappings
  scenarios:
    - scenarios/order-created-happy-path.yaml
  env:
    - name: APP_URL
      value: http://my-service:8080
```

The chart sets the addresses and the tokens of its own services, so a
`citadel.yaml` that reads `${WIREMOCK_URL}`, `${EVENT_TRIGGER_URL}` and the
other variables of `.env.example` works with no change. Set `APP_URL` and each
other variable that the chart does not know in `citadelTest.env`.

A WireMock webhook calls the trigger by its address in the mapping. In the
cluster, that is `http://<release>-event-trigger:8080`. A mapping from the
compose stack names `http://event-trigger:8080`, so give the trigger pod a
Service with that name, or change the URL in the mapping.

Run the scenarios after the deploy:

```bash
helm test my-env --timeout 10m
kubectl logs my-env-citadel-test
```

The log holds the JSON event stream of the run. The pod writes the JUnit
report to `/work/junit.xml` in `citadelTest.workVolume`. The default volume is
an `emptyDir`, so the report goes away with the pod.

### From the pipeline runner

A runner that reaches the services can run the image directly. This GitHub
Actions job runs the scenarios after a deploy:

```yaml
jobs:
  scenarios:
    runs-on: ubuntu-latest
    needs: deploy
    steps:
      - uses: actions/checkout@v4
      - name: Run the scenarios
        run: |
          set +e
          docker run --rm --network host \
            -v "$PWD/simulation:/pack" -w /pack \
            --env-file ci.env \
            ghcr.io/andersonten/citadel:0.2.0 \
            run --config citadel.yaml --junit /pack/junit.xml \
            scenarios/order-created-happy-path.yaml
          code=$?
          case "$code" in
            0) echo "Every scenario passed." ;;
            1) echo "::error title=Scenario failed::The application does not do what a scenario expects." ;;
            3|5) echo "::error title=Environment problem::citadel exited $code. The environment is not ready, so this is not an application failure." ;;
            *) echo "::error title=citadel exited $code::Read the step log." ;;
          esac
          exit "$code"
      - uses: actions/upload-artifact@v4
        if: always()
        with:
          name: junit
          path: simulation/junit.xml
```

The exit code tells the application failure from the environment problem:

- Exit 1 means a step or an assertion failed. That is an application failure.
- Exit 3 means the environment is not ready, for example a target that does
  not answer. Exit 5 means another run holds the environment lock. Both are
  environment problems, and a retry can pass.
- Exit 2 means invalid input, for example a scenario that does not parse.

The README lists every exit code.

## Checklist for a new team

1. Create `simulation/` with the subdirectories listed above.
2. Write `citadel.yaml` with the targets for the application. Set
   `environment.allowReset: true`.
3. Add a compose file that starts the stack beside the application and creates
   the reset guard markers.
4. Create `.env.example` with the host-side connection values.
5. Write one WireMock stub for the most common upstream query.
6. Write one payload file for the most common inbound event.
7. Write a single scenario that publishes the event, waits for the application
   to process it, and asserts the outcome.
8. Run `citadel doctor` and fix every reported problem.
9. Run the scenario. Exit code 0 means it works.
10. Add `simulation/` content to version control. Add `.env` to `.gitignore`.
11. Add a `contracts` block, run `citadel contracts pull`, and commit
    `simulation/contracts`.

Start with one workflow. Expand to more scenarios after the first one passes.

## Reference

- `docs/sdd.md` in the SimCitadel repository is the design source of truth. It
  specifies the architecture, every component, the run lifecycle, the scenario
  format, and the messaging topology.
- `examples/reference/` in the SimCitadel repository is a complete scenario
  pack that demonstrates every content type.
- `docs/contracts-design.md` in the SimCitadel repository specifies the
  contract checks and `citadel contracts pull`.
- Run `citadel run -help`, `citadel doctor -help`, and `citadel validate -help`
  for the full flag surface of each command.
