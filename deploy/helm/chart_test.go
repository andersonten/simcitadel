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
	"errors"
	"io"
	"os/exec"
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
	args := []string{"template", release, chartDir}
	for _, s := range sets {
		args = append(args, "--set", s)
	}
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
		"Secret/rel-app-db-auth",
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
