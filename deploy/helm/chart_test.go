//go:build chart

// Package helm holds the render tests of the citadel-stack chart of SDD
// section 11.2. The tests run helm template, so they need the helm binary.
//
// Run them with:
//
//	go test -tags=chart ./deploy/helm/...
package helm

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	chartDir = "citadel-stack"
	release  = "rel"
)

// object is the part of a rendered manifest that the tests read.
type object struct {
	Kind     string `yaml:"kind"`
	Metadata struct {
		Name        string            `yaml:"name"`
		Annotations map[string]string `yaml:"annotations"`
	} `yaml:"metadata"`
	Spec map[string]any `yaml:"spec"`
	Data map[string]any `yaml:"data"`

	raw string
}

func (o object) id() string { return o.Kind + "/" + o.Metadata.Name }

// render runs helm template with the given --set values. It returns the
// rendered objects, or the standard error of helm when the render fails.
func render(t *testing.T, sets ...string) ([]object, string) {
	t.Helper()
	var args []string
	for _, s := range sets {
		args = append(args, "--set", s)
	}
	return renderArgs(t, args...)
}

// renderValues is render with a values file, which replaces a default map
// where --set merges into it.
func renderValues(t *testing.T, values string) []object {
	t.Helper()
	path := filepath.Join(t.TempDir(), "values.yaml")
	if err := os.WriteFile(path, []byte(values), 0o600); err != nil {
		t.Fatalf("write values: %v", err)
	}
	objects, stderr := renderArgs(t, "--values", path)
	if stderr != "" {
		t.Fatalf("helm template failed: %s", stderr)
	}
	return objects
}

func renderArgs(t *testing.T, extra ...string) ([]object, string) {
	t.Helper()
	args := append([]string{"template", release, chartDir}, extra...)
	cmd := exec.Command("helm", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return nil, stderr.String()
	}
	if err != nil {
		t.Fatalf("run helm template: %v", err)
	}

	var objects []object
	decoder := yaml.NewDecoder(&stdout)
	for {
		var node yaml.Node
		if err := decoder.Decode(&node); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("parse rendered manifest: %v", err)
		}
		var obj object
		if err := node.Decode(&obj); err != nil {
			t.Fatalf("decode rendered object: %v", err)
		}
		if obj.Kind == "" {
			continue
		}
		raw, err := yaml.Marshal(&node)
		if err != nil {
			t.Fatalf("marshal rendered object: %v", err)
		}
		obj.raw = string(raw)
		objects = append(objects, obj)
	}
	return objects, ""
}

func mustRender(t *testing.T, sets ...string) []object {
	t.Helper()
	objects, stderr := render(t, sets...)
	if stderr != "" {
		t.Fatalf("helm template failed: %s", stderr)
	}
	return objects
}

func ids(objects []object) []string {
	out := make([]string, 0, len(objects))
	for _, o := range objects {
		out = append(out, o.id())
	}
	slices.Sort(out)
	return out
}

func find(t *testing.T, objects []object, id string) object {
	t.Helper()
	for _, o := range objects {
		if o.id() == id {
			return o
		}
	}
	t.Fatalf("no object %s in %v", id, ids(objects))
	return object{}
}

// existingServices disables the three services of the chart and points the
// sidecars and the hook at an existing broker.
var existingServices = []string{
	"rabbitmq.enabled=false",
	"wiremock.enabled=false",
	"appDb.enabled=false",
	"rabbitmq.existingSecret=shared-broker",
	"rabbitmq.existingSecretKey=url",
	"rabbitmq.managementUrl=http://broker.shared.svc:15672/",
}

func TestChart_DefaultValues_RendersEveryService(t *testing.T) {
	objects := mustRender(t)

	want := []string{
		"ConfigMap/rel-app-db-init",
		"ConfigMap/rel-rabbitmq-policy",
		"Deployment/rel-app-db",
		"Deployment/rel-event-capture",
		"Deployment/rel-event-trigger",
		"Deployment/rel-rabbitmq",
		"Deployment/rel-wiremock",
		"Job/rel-ae-policy",
		"NetworkPolicy/rel-event-capture",
		"NetworkPolicy/rel-event-trigger",
		"Secret/rel-app-db-auth",
		"Secret/rel-event-capture-token",
		"Secret/rel-event-trigger-token",
		"Secret/rel-rabbitmq-auth",
		"Service/rel-app-db",
		"Service/rel-event-capture",
		"Service/rel-event-trigger",
		"Service/rel-rabbitmq",
		"Service/rel-wiremock",
	}
	if got := ids(objects); !slices.Equal(got, want) {
		t.Errorf("rendered objects:\n got %v\nwant %v", got, want)
	}
}

func TestChart_DefaultValues_SetsNoImagePullSecret(t *testing.T) {
	for _, o := range mustRender(t) {
		if strings.Contains(o.raw, "imagePullSecrets") {
			t.Errorf("%s references an image pull secret, but the images are public", o.id())
		}
	}
}

func TestChart_ImagePullSecretSet_ReachesEveryPod(t *testing.T) {
	for _, o := range mustRender(t, "global.imagePullSecrets[0].name=registry") {
		if o.Kind != "Deployment" && o.Kind != "Job" {
			continue
		}
		if !strings.Contains(o.raw, "name: registry") {
			t.Errorf("%s does not reference the image pull secret", o.id())
		}
	}
}

func TestChart_ServicesDisabled_RendersOnlySidecarsAndHook(t *testing.T) {
	objects := mustRender(t, existingServices...)

	want := []string{
		"ConfigMap/rel-rabbitmq-policy",
		"Deployment/rel-event-capture",
		"Deployment/rel-event-trigger",
		"Job/rel-ae-policy",
		"NetworkPolicy/rel-event-capture",
		"NetworkPolicy/rel-event-trigger",
		"Secret/rel-event-capture-token",
		"Secret/rel-event-trigger-token",
		"Service/rel-event-capture",
		"Service/rel-event-trigger",
	}
	if got := ids(objects); !slices.Equal(got, want) {
		t.Errorf("rendered objects:\n got %v\nwant %v", got, want)
	}
}

func TestChart_ServicesAndHookDisabled_RendersOnlySidecars(t *testing.T) {
	objects := mustRender(t, append(slices.Clone(existingServices), "aePolicy.enabled=false")...)

	want := []string{
		"Deployment/rel-event-capture",
		"Deployment/rel-event-trigger",
		"NetworkPolicy/rel-event-capture",
		"NetworkPolicy/rel-event-trigger",
		"Secret/rel-event-capture-token",
		"Secret/rel-event-trigger-token",
		"Service/rel-event-capture",
		"Service/rel-event-trigger",
	}
	if got := ids(objects); !slices.Equal(got, want) {
		t.Errorf("rendered objects:\n got %v\nwant %v", got, want)
	}
}

func TestChart_ExistingBroker_SidecarsReadTheExistingSecret(t *testing.T) {
	objects := mustRender(t, existingServices...)

	for _, id := range []string{"Deployment/rel-event-trigger", "Deployment/rel-event-capture"} {
		raw := find(t, objects, id).raw
		if !strings.Contains(raw, "name: shared-broker") || !strings.Contains(raw, "key: url") {
			t.Errorf("%s does not read the AMQP URL from shared-broker/url:\n%s", id, raw)
		}
		if strings.Contains(raw, "rel-rabbitmq-auth") {
			t.Errorf("%s still reads the chart broker Secret", id)
		}
	}
}

func TestChart_ExistingBroker_HookUsesTheManagementURL(t *testing.T) {
	job := find(t, mustRender(t, append(slices.Clone(existingServices), "rabbitmq.vhost=team-a")...), "Job/rel-ae-policy").raw

	if !strings.Contains(job, `API="http://broker.shared.svc:15672/api"`) {
		t.Errorf("the hook does not call the configured management URL:\n%s", job)
	}
	if strings.Contains(job, "rel-rabbitmq:") || strings.Contains(job, "rel-rabbitmq-auth") {
		t.Errorf("the hook still addresses the chart broker:\n%s", job)
	}
	if strings.Contains(job, "/vhosts/") || strings.Contains(job, "/permissions/") {
		t.Errorf("the hook creates a vhost on a broker that the chart does not own:\n%s", job)
	}
	if strings.Contains(job, "/definitions") {
		t.Errorf("the hook imports definitions, which needs the administrator tag:\n%s", job)
	}
	for _, want := range []string{
		"$API/exchanges/team-a/citadel.unroutable.ae",
		"$API/queues/team-a/citadel.unroutable",
		"$API/bindings/team-a/e/citadel.unroutable.ae/q/citadel.unroutable",
		"$API/exchanges/team-a/citadel.environment.rel",
		"$API/policies/team-a/citadel-alternate-exchange",
	} {
		if !strings.Contains(job, want) {
			t.Errorf("the hook does not call %s:\n%s", want, job)
		}
	}
	for _, want := range []string{"name: shared-broker", "key: username", "key: password"} {
		if !strings.Contains(job, want) {
			t.Errorf("the hook does not read %q for the management credentials:\n%s", want, job)
		}
	}
}

func TestChart_ExistingBroker_ManagementSecretOverridesTheCredentials(t *testing.T) {
	sets := append(slices.Clone(existingServices),
		"rabbitmq.managementSecret=broker-admin",
		"rabbitmq.managementUsernameKey=user",
		"rabbitmq.managementPasswordKey=pass",
	)
	job := find(t, mustRender(t, sets...), "Job/rel-ae-policy").raw

	for _, want := range []string{"name: broker-admin", "key: user", "key: pass"} {
		if !strings.Contains(job, want) {
			t.Errorf("the hook does not read %q:\n%s", want, job)
		}
	}
}

func TestChart_ChartBroker_HookCreatesANamedVHost(t *testing.T) {
	job := find(t, mustRender(t, "rabbitmq.vhost=team-a"), "Job/rel-ae-policy").raw

	if !strings.Contains(job, `API="http://rel-rabbitmq:15672/api"`) {
		t.Errorf("the hook does not call the chart broker:\n%s", job)
	}
	if !strings.Contains(job, "/vhosts/team-a") {
		t.Errorf("the hook does not create the vhost of the chart broker:\n%s", job)
	}
}

func TestChart_AppDBDisabled_RendersNoMarkerTable(t *testing.T) {
	for _, o := range mustRender(t, "appDb.enabled=false") {
		if strings.Contains(o.Metadata.Name, "app-db") || strings.Contains(o.raw, "citadel_environment") {
			t.Errorf("%s renders with appDb.enabled=false", o.id())
		}
	}
}

func TestChart_RequiredValueMissing_FailsTheRender(t *testing.T) {
	tests := []struct {
		name string
		sets []string
		want string
	}{
		{
			name: "existing broker without a secret",
			sets: []string{"rabbitmq.enabled=false", "rabbitmq.managementUrl=http://broker:15672"},
			want: "rabbitmq.existingSecret is required when rabbitmq.enabled is false",
		},
		{
			name: "existing broker without a secret key",
			sets: []string{
				"rabbitmq.enabled=false", "rabbitmq.existingSecret=shared-broker",
				"rabbitmq.existingSecretKey=", "rabbitmq.managementUrl=http://broker:15672",
			},
			want: "rabbitmq.existingSecretKey is required when rabbitmq.enabled is false",
		},
		{
			name: "existing broker without a management URL",
			sets: []string{"rabbitmq.enabled=false", "rabbitmq.existingSecret=shared-broker"},
			want: "rabbitmq.managementUrl is required when rabbitmq.enabled is false and aePolicy.enabled is true",
		},
		{
			name: "a network policy without a client label",
			sets: []string{"networkPolicy.clientLabels=null"},
			want: "networkPolicy.clientLabels needs at least one label",
		},
		{
			name: "debezium without the chart app-db and without a host",
			sets: []string{"debezium.enabled=true", "appDb.enabled=false"},
			want: "debezium.database.host is required when appDb.enabled is false",
		},
		{
			name: "debezium with a database host and without a secret",
			sets: []string{"debezium.enabled=true", "debezium.database.host=pg.shared.svc"},
			want: "debezium.database.existingSecret is required when debezium.database.host is set",
		},
		{
			name: "debezium with an existing broker and without a host",
			sets: append(slices.Clone(existingServices), "debezium.enabled=true", "appDb.enabled=true"),
			want: "debezium.broker.host is required when rabbitmq.enabled is false",
		},
		{
			name: "a test pod without a config",
			sets: []string{"citadelTest.enabled=true", "citadelTest.scenarios[0]=scenarios/a.yaml"},
			want: "citadelTest.config.configMap is required when citadelTest.enabled is true",
		},
		{
			name: "a test pod without a scenario",
			sets: []string{"citadelTest.enabled=true", "citadelTest.config.configMap=team-a-config"},
			want: "citadelTest.scenarios needs at least one scenario path",
		},
		{
			name: "an existing token secret without a key",
			sets: []string{"eventCapture.auth.existingSecret=team-tokens", "eventCapture.auth.existingSecretKey="},
			want: "existingSecretKey is required when auth.existingSecret is set",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, stderr := render(t, tt.sets...)
			if stderr == "" {
				t.Fatalf("the render passed, want a failure that says %q", tt.want)
			}
			if !strings.Contains(stderr, tt.want) {
				t.Errorf("the render failed with %q, want %q", stderr, tt.want)
			}
		})
	}
}

func TestChart_ExistingBrokerWithoutHook_NeedsNoManagementURL(t *testing.T) {
	_, stderr := render(t, "rabbitmq.enabled=false", "rabbitmq.existingSecret=shared-broker", "aePolicy.enabled=false")
	if stderr != "" {
		t.Errorf("the render failed without the hook: %s", stderr)
	}
}

// sidecars are the two components behind the bearer token of SDD section 3.3,
// with the env var that each one reads.
var sidecars = []struct{ component, env, values string }{
	{"event-trigger", "EVENT_TRIGGER_TOKEN", "eventTrigger"},
	{"event-capture", "EVENT_CAPTURE_TOKEN", "eventCapture"},
}

// secretToken returns the decoded token of a rendered Secret.
func secretToken(t *testing.T, secret object) string {
	t.Helper()
	encoded, _ := secret.Data["token"].(string)
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("%s holds no base64 token: %v", secret.id(), err)
	}
	return string(decoded)
}

// tokenRef returns the Secret name and key that a Deployment reads env from.
func tokenRef(t *testing.T, deployment object, env string) (string, string) {
	t.Helper()
	var d struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct {
						Env []struct {
							Name      string `yaml:"name"`
							ValueFrom struct {
								SecretKeyRef struct {
									Name string `yaml:"name"`
									Key  string `yaml:"key"`
								} `yaml:"secretKeyRef"`
							} `yaml:"valueFrom"`
						} `yaml:"env"`
					} `yaml:"containers"`
				} `yaml:"spec"`
			} `yaml:"template"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(deployment.raw), &d); err != nil {
		t.Fatalf("decode %s: %v", deployment.id(), err)
	}
	for _, c := range d.Spec.Template.Spec.Containers {
		for _, e := range c.Env {
			if e.Name == env {
				return e.ValueFrom.SecretKeyRef.Name, e.ValueFrom.SecretKeyRef.Key
			}
		}
	}
	t.Fatalf("%s sets no %s", deployment.id(), env)
	return "", ""
}

func TestChart_DefaultValues_GeneratesATokenPerSidecar(t *testing.T) {
	objects := mustRender(t)

	tokens := map[string]bool{}
	for _, s := range sidecars {
		secret := find(t, objects, "Secret/rel-"+s.component+"-token")
		token := secretToken(t, secret)
		if len(token) < 32 {
			t.Errorf("%s holds a token of %d characters, want at least 32", secret.id(), len(token))
		}
		tokens[token] = true

		name, key := tokenRef(t, find(t, objects, "Deployment/rel-"+s.component), s.env)
		if name != secret.Metadata.Name || key != "token" {
			t.Errorf("%s reads %s from %s/%s, want %s/token", s.component, s.env, name, key, secret.Metadata.Name)
		}
	}
	if len(tokens) != len(sidecars) {
		t.Error("the two sidecars share one generated token, want one token each")
	}
}

func TestChart_TokenValue_IsWrittenToTheSecret(t *testing.T) {
	for _, s := range sidecars {
		objects := mustRender(t, s.values+".auth.token=given-token")
		if got := secretToken(t, find(t, objects, "Secret/rel-"+s.component+"-token")); got != "given-token" {
			t.Errorf("%s token = %q, want the given value", s.component, got)
		}
	}
}

func TestChart_ExistingTokenSecret_ReadsItAndRendersNoSecret(t *testing.T) {
	for _, s := range sidecars {
		objects := mustRender(t, s.values+".auth.existingSecret=team-tokens", s.values+".auth.existingSecretKey="+s.component)
		for _, o := range objects {
			if o.id() == "Secret/rel-"+s.component+"-token" {
				t.Errorf("the chart renders %s next to the existing Secret", o.id())
			}
		}
		name, key := tokenRef(t, find(t, objects, "Deployment/rel-"+s.component), s.env)
		if name != "team-tokens" || key != s.component {
			t.Errorf("%s reads %s from %s/%s, want team-tokens/%s", s.component, s.env, name, key, s.component)
		}
	}
}

// policyPeers returns the pod label sets and the ports of the ingress rules.
func policyPeers(t *testing.T, policy object) ([]map[string]string, []int) {
	t.Helper()
	var p struct {
		Spec struct {
			PodSelector struct {
				MatchLabels map[string]string `yaml:"matchLabels"`
			} `yaml:"podSelector"`
			PolicyTypes []string `yaml:"policyTypes"`
			Ingress     []struct {
				From []struct {
					PodSelector *struct {
						MatchLabels map[string]string `yaml:"matchLabels"`
					} `yaml:"podSelector"`
					NamespaceSelector any `yaml:"namespaceSelector"`
					IPBlock           any `yaml:"ipBlock"`
				} `yaml:"from"`
				Ports []struct {
					Port int `yaml:"port"`
				} `yaml:"ports"`
			} `yaml:"ingress"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(policy.raw), &p); err != nil {
		t.Fatalf("decode %s: %v", policy.id(), err)
	}
	if !slices.Equal(p.Spec.PolicyTypes, []string{"Ingress"}) {
		t.Errorf("%s policyTypes = %v, want [Ingress]", policy.id(), p.Spec.PolicyTypes)
	}
	var peers []map[string]string
	var ports []int
	for _, rule := range p.Spec.Ingress {
		for _, from := range rule.From {
			if from.PodSelector == nil || from.NamespaceSelector != nil || from.IPBlock != nil {
				t.Errorf("%s admits a peer that is not a pod of the namespace: %+v", policy.id(), from)
				continue
			}
			peers = append(peers, from.PodSelector.MatchLabels)
		}
		for _, port := range rule.Ports {
			ports = append(ports, port.Port)
		}
	}
	return peers, ports
}

func TestChart_NetworkPolicy_AdmitsOnlyLabelledClientsOnTheServicePort(t *testing.T) {
	client := map[string]string{"citadel.io/client": "true"}
	wiremock := map[string]string{"app.kubernetes.io/name": "rel-wiremock", "app.kubernetes.io/instance": "rel"}

	tests := []struct {
		name      string
		values    string
		component string
		want      []map[string]string
	}{
		{"trigger with the chart WireMock", "", "event-trigger", []map[string]string{client, wiremock}},
		{"capture with the chart WireMock", "", "event-capture", []map[string]string{client}},
		{"trigger without the chart WireMock", "wiremock: {enabled: false}", "event-trigger", []map[string]string{client}},
		{"a custom client label", `networkPolicy: {clientLabels: {"citadel.io/client": null, team: a}}`, "event-trigger", []map[string]string{{"team": "a"}, wiremock}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			policy := find(t, renderValues(t, tt.values), "NetworkPolicy/rel-"+tt.component)
			peers, ports := policyPeers(t, policy)
			if len(peers) != len(tt.want) {
				t.Fatalf("peers = %v, want %v", peers, tt.want)
			}
			for i := range peers {
				if !mapsEqual(peers[i], tt.want[i]) {
					t.Errorf("peer %d = %v, want %v", i, peers[i], tt.want[i])
				}
			}
			if !slices.Equal(ports, []int{8080}) {
				t.Errorf("ports = %v, want [8080]", ports)
			}
		})
	}
}

func TestChart_NetworkPolicyDisabled_RendersNoPolicy(t *testing.T) {
	for _, o := range mustRender(t, "networkPolicy.enabled=false") {
		if o.Kind == "NetworkPolicy" {
			t.Errorf("%s renders with networkPolicy.enabled=false", o.id())
		}
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestChart_DefaultValues_RendersNoDebezium(t *testing.T) {
	for _, o := range mustRender(t) {
		if strings.Contains(o.Metadata.Name, "debezium") {
			t.Errorf("%s renders with the default values, want debezium off", o.id())
		}
	}
}

func TestChart_DebeziumEnabled_RunsOneInstanceAgainstTheChartServices(t *testing.T) {
	objects := mustRender(t, "debezium.enabled=true", "rabbitmq.vhost=team-a")
	find(t, objects, "Service/rel-debezium")
	deployment := find(t, objects, "Deployment/rel-debezium")

	if replicas := deployment.Spec["replicas"]; replicas != 1 {
		t.Errorf("replicas = %v, want 1, because a second instance publishes every row twice", replicas)
	}
	strategy, _ := deployment.Spec["strategy"].(map[string]any)
	if strategy["type"] != "Recreate" {
		t.Errorf("strategy = %v, want Recreate, so a rollout never runs two instances", strategy)
	}
	for _, want := range []string{
		`value: "rel-app-db"`,
		`value: "rel-rabbitmq"`,
		`value: "team-a"`,
		"name: rel-app-db-auth",
		"name: rel-rabbitmq-auth",
		`value: "pe_outbox_slot"`,
		`value: "public.outbox"`,
		"readOnlyRootFilesystem: true",
		"name: wait-for-table",
	} {
		if !strings.Contains(deployment.raw, want) {
			t.Errorf("the Debezium Deployment does not hold %q", want)
		}
	}
}

func TestChart_DebeziumWaitForTableDisabled_RendersNoInitContainer(t *testing.T) {
	deployment := find(t, mustRender(t, "debezium.enabled=true", "debezium.waitForTable.enabled=false"), "Deployment/rel-debezium")
	if strings.Contains(deployment.raw, "initContainers") {
		t.Error("the Debezium Deployment holds an init container with debezium.waitForTable.enabled=false")
	}
}

func TestChart_DebeziumExistingServices_ReadsTheExistingSecrets(t *testing.T) {
	sets := append([]string{
		"debezium.enabled=true",
		"debezium.database.host=pg.shared.svc",
		"debezium.database.existingSecret=app-db-credentials",
		"debezium.database.name=publishing",
		"debezium.broker.host=broker.shared.svc",
		"debezium.broker.existingSecret=broker-credentials",
	}, existingServices...)
	deployment := find(t, mustRender(t, sets...), "Deployment/rel-debezium")

	for _, want := range []string{
		`value: "pg.shared.svc"`,
		`value: "publishing"`,
		"name: app-db-credentials",
		`value: "broker.shared.svc"`,
		"name: broker-credentials",
	} {
		if !strings.Contains(deployment.raw, want) {
			t.Errorf("the Debezium Deployment does not hold %q", want)
		}
	}
	for _, unwanted := range []string{"rel-app-db", "rel-rabbitmq"} {
		if strings.Contains(deployment.raw, unwanted) {
			t.Errorf("the Debezium Deployment names the chart service %q with the services disabled", unwanted)
		}
	}
}

// citadelTestSets enables the helm test pod with one pack entry and one
// scenario.
var citadelTestSets = []string{
	"citadelTest.enabled=true",
	"citadelTest.config.configMap=team-a-config",
	"citadelTest.pack[0].configMap=team-a-scenarios",
	"citadelTest.pack[0].path=scenarios",
	"citadelTest.scenarios[0]=scenarios/happy-path.yaml",
}

// podEnv returns the environment of the first container of a Pod, by name.
// A variable from valueFrom maps to the name of its Secret.
func podEnv(t *testing.T, pod object) map[string]string {
	t.Helper()
	containers, _ := pod.Spec["containers"].([]any)
	if len(containers) == 0 {
		t.Fatalf("%s has no container", pod.id())
	}
	container, _ := containers[0].(map[string]any)
	env := make(map[string]string)
	entries, _ := container["env"].([]any)
	for _, entry := range entries {
		variable, _ := entry.(map[string]any)
		name, _ := variable["name"].(string)
		if _, seen := env[name]; seen {
			t.Errorf("%s sets %s two times", pod.id(), name)
		}
		if value, ok := variable["value"].(string); ok {
			env[name] = value
			continue
		}
		from, _ := variable["valueFrom"].(map[string]any)
		ref, _ := from["secretKeyRef"].(map[string]any)
		secret, _ := ref["name"].(string)
		env[name] = "secret:" + secret
	}
	return env
}

func TestChart_CitadelTestEnabled_RendersAHelmTestPodThatRunsTheScenarios(t *testing.T) {
	pod := find(t, mustRender(t, citadelTestSets...), "Pod/rel-citadel-test")

	if hook := pod.Metadata.Annotations["helm.sh/hook"]; hook != "test" {
		t.Errorf("helm.sh/hook = %q, want test", hook)
	}
	if policy := pod.Spec["restartPolicy"]; policy != "Never" {
		t.Errorf("restartPolicy = %v, want Never, so the exit code of citadel is the result", policy)
	}
	for _, want := range []string{
		`citadel.io/client: "true"`,
		"- run",
		"- --config=/pack/citadel.yaml",
		"- --junit=/work/junit.xml",
		`- "scenarios/happy-path.yaml"`,
		"mountPath: /pack/scenarios",
		"name: team-a-scenarios",
		"name: team-a-config",
		"readOnlyRootFilesystem: true",
	} {
		if !strings.Contains(pod.raw, want) {
			t.Errorf("the test pod does not hold %q", want)
		}
	}

	env := podEnv(t, pod)
	for name, want := range map[string]string{
		"WIREMOCK_URL":            "http://rel-wiremock:8080",
		"WIREMOCK_ADMIN_URL":      "http://rel-wiremock:8080/__admin",
		"EVENT_TRIGGER_URL":       "http://rel-event-trigger:8080",
		"EVENT_TRIGGER_TOKEN":     "secret:rel-event-trigger-token",
		"EVENT_CAPTURE_URL":       "http://rel-event-capture:8080",
		"EVENT_CAPTURE_TOKEN":     "secret:rel-event-capture-token",
		"RABBITMQ_AMQP_URL":       "secret:rel-rabbitmq-auth",
		"RABBITMQ_MANAGEMENT_URL": "http://rel-rabbitmq:15672",
		"APP_DB_DSN":              "postgres://$(CITADEL_TEST_APP_DB_USER):$(CITADEL_TEST_APP_DB_PASSWORD)@rel-app-db:5432/$(CITADEL_TEST_APP_DB_NAME)?sslmode=disable",
	} {
		if got := env[name]; got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestChart_CitadelTestEnvOverride_ReplacesTheChartValue(t *testing.T) {
	sets := append(slices.Clone(citadelTestSets),
		"citadelTest.env[0].name=WIREMOCK_URL",
		"citadelTest.env[0].value=http://wiremock.platform.svc:8080",
		"citadelTest.env[1].name=APP_URL",
		"citadelTest.env[1].value=http://app:8080",
	)
	env := podEnv(t, find(t, mustRender(t, sets...), "Pod/rel-citadel-test"))

	if got := env["WIREMOCK_URL"]; got != "http://wiremock.platform.svc:8080" {
		t.Errorf("WIREMOCK_URL = %q, want the value of citadelTest.env", got)
	}
	if got := env["APP_URL"]; got != "http://app:8080" {
		t.Errorf("APP_URL = %q, want the value of citadelTest.env", got)
	}
}

func TestChart_CitadelTestExistingServices_SetsNoChartServiceAddress(t *testing.T) {
	sets := append(slices.Clone(existingServices), citadelTestSets...)
	env := podEnv(t, find(t, mustRender(t, sets...), "Pod/rel-citadel-test"))

	for _, name := range []string{"WIREMOCK_URL", "WIREMOCK_ADMIN_URL", "APP_DB_DSN"} {
		if value, ok := env[name]; ok {
			t.Errorf("%s = %q with the chart service disabled, want no value", name, value)
		}
	}
	if got := env["RABBITMQ_AMQP_URL"]; got != "secret:shared-broker" {
		t.Errorf("RABBITMQ_AMQP_URL = %q, want the existing Secret", got)
	}
	if got := env["RABBITMQ_MANAGEMENT_URL"]; got != "http://broker.shared.svc:15672/" {
		t.Errorf("RABBITMQ_MANAGEMENT_URL = %q, want rabbitmq.managementUrl", got)
	}
}
