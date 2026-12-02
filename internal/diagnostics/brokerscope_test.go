package diagnostics

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andersonten/simcitadel/internal/config"
)

// vhostManagementAPI serves the policies and the queues of each vhost on the
// escaped paths of the real management API. A path without a vhost, or with
// another vhost, answers 404, so a check that reads the whole broker fails.
func vhostManagementAPI(t *testing.T, policies, queues map[string]string) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.EscapedPath()
		for vhost, body := range policies {
			if path == "/api/policies/"+vhost {
				fmt.Fprint(w, body)
				return
			}
		}
		for vhost, body := range queues {
			if path == "/api/queues/"+vhost {
				fmt.Fprint(w, body)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// scopedBrokerConfig returns a config for one environment whose broker vhost is
// the path of amqpUrl.
func scopedBrokerConfig(managementURL, amqpPath, namePrefix, queuePrefix string) *config.CitadelConfig {
	return &config.CitadelConfig{
		Environment: config.EnvironmentConfig{Name: "pr-1", NamePrefix: namePrefix},
		Reset:       config.ResetConfig{QueuePrefix: queuePrefix},
		Targets: config.TargetsConfig{
			RabbitMQ: &config.RabbitMQTarget{
				AMQPURL:       "amqp://citadel:citadel-secret@127.0.0.1:5672" + amqpPath,
				ManagementURL: managementURL,
			},
		},
	}
}

// TestCheckAlternateExchange_NamedVHost_FindsThePolicyOfThisEnvironment holds
// the alternate-exchange row of SDD section 12.3 for a prefixed environment. The
// check reads the policies of its own vhost, and it finds the policy by the
// alternate exchange that the policy names, because the chart lets the policy
// name vary.
func TestCheckAlternateExchange_NamedVHost_FindsThePolicyOfThisEnvironment(t *testing.T) {
	srv := vhostManagementAPI(t, map[string]string{
		"team-a": `[{"name":"pr-1-ae","vhost":"team-a","definition":{"alternate-exchange":"pr-1.unroutable.ae"}}]`,
	}, nil)

	got := checkAlternateExchange(context.Background(), scopedBrokerConfig(srv.URL, "/team-a", "pr-1.", ""))

	if got.Status != statusPass {
		t.Fatalf("status = %q, want pass. Message: %q", got.Status, got.Message)
	}
	if !strings.Contains(got.Message, "pr-1-ae") {
		t.Errorf("message %q does not name the policy it found", got.Message)
	}
}

// TestCheckAlternateExchange_PolicyOfAnotherEnvironment_FailsWithTheConfiguredNames
// proves that the policy of a second environment does not satisfy the check,
// and that the remediation names the vhost and the alternate exchange of this
// environment.
func TestCheckAlternateExchange_PolicyOfAnotherEnvironment_FailsWithTheConfiguredNames(t *testing.T) {
	srv := vhostManagementAPI(t, map[string]string{
		"team-a": `[{"name":"citadel-alternate-exchange","vhost":"team-a","definition":{"alternate-exchange":"citadel.unroutable.ae"}}]`,
	}, nil)

	got := checkAlternateExchange(context.Background(), scopedBrokerConfig(srv.URL, "/team-a", "pr-1.", ""))

	if got.Status != statusFail {
		t.Fatalf("status = %q, want fail. Message: %q", got.Status, got.Message)
	}
	for _, want := range []string{"PUT /api/policies/team-a/pr-1-alternate-exchange", `"alternate-exchange":"pr-1.unroutable.ae"`} {
		if !strings.Contains(got.Remediation, want) {
			t.Errorf("remediation %q does not contain %q", got.Remediation, want)
		}
	}
}

// TestCheckAlternateExchange_DefaultVHost_RemediationKeepsTheEscapedPath keeps
// the remediation of the default environment equal to the policy that compose
// and the chart apply.
func TestCheckAlternateExchange_DefaultVHost_RemediationKeepsTheEscapedPath(t *testing.T) {
	srv := vhostManagementAPI(t, map[string]string{"%2F": `[]`}, nil)

	got := checkAlternateExchange(context.Background(), scopedBrokerConfig(srv.URL, "/", "", ""))

	if got.Status != statusFail {
		t.Fatalf("status = %q, want fail. Message: %q", got.Status, got.Message)
	}
	want := `PUT /api/policies/%2F/citadel-alternate-exchange and the body {"pattern":"^(public|private)\\.","apply-to":"exchanges","priority":0,"definition":{"alternate-exchange":"citadel.unroutable.ae"}}`
	if !strings.Contains(got.Remediation, want) {
		t.Errorf("remediation = %q, want it to contain %q", got.Remediation, want)
	}
}

// TestCheckResetScope_QueuePrefix_ListsTheQueuesThatResetPurges holds the doctor
// part of issue 14: doctor names the vhost and every queue that a reset
// empties, and no queue outside that scope.
func TestCheckResetScope_QueuePrefix_ListsTheQueuesThatResetPurges(t *testing.T) {
	srv := vhostManagementAPI(t, nil, map[string]string{
		"shared": `[{"name":"team-a.inbox"},{"name":"team-b.inbox"},{"name":"pr-1.spy.public.a.v1"},{"name":"pr-1.lock"},{"name":"pr-2.unroutable"}]`,
	})

	got := checkResetScope(context.Background(), scopedBrokerConfig(srv.URL, "/shared", "pr-1.", "team-a."))

	if got.Status != statusPass {
		t.Fatalf("status = %q, want pass. Message: %q", got.Status, got.Message)
	}
	for _, want := range []string{"vhost shared", "team-a.inbox", "pr-1.spy.public.a.v1"} {
		if !strings.Contains(got.Message, want) {
			t.Errorf("message %q does not contain %q", got.Message, want)
		}
	}
	for _, unwanted := range []string{"team-b.inbox", "pr-2.unroutable", "pr-1.lock,"} {
		if strings.Contains(got.Message, unwanted) {
			t.Errorf("message %q lists %q, which the reset does not purge", got.Message, unwanted)
		}
	}
}

// TestCheckResetScope_NoQueuePrefix_WarnsThatTheWholeVHostIsPurged makes the
// default scope visible, because it is the one that empties the queues of
// another team on a shared vhost.
func TestCheckResetScope_NoQueuePrefix_WarnsThatTheWholeVHostIsPurged(t *testing.T) {
	srv := vhostManagementAPI(t, nil, map[string]string{
		"%2F": `[{"name":"app.inbox"},{"name":"other-team.inbox"}]`,
	})

	got := checkResetScope(context.Background(), scopedBrokerConfig(srv.URL, "/", "", ""))

	if got.Status != statusPass {
		t.Fatalf("status = %q, want pass. Message: %q", got.Status, got.Message)
	}
	for _, want := range []string{"vhost /", "app.inbox", "other-team.inbox", "reset.queuePrefix"} {
		if !strings.Contains(got.Message, want) {
			t.Errorf("message %q does not contain %q", got.Message, want)
		}
	}
}

// TestCheckResetScope_NoManagementURL_Skips keeps the check inside the
// pass, fail and skip set of SDD section 12.3.
func TestCheckResetScope_NoManagementURL_Skips(t *testing.T) {
	got := checkResetScope(context.Background(), &config.CitadelConfig{})
	if got.Status != statusSkip {
		t.Errorf("status = %q, want skip", got.Status)
	}
}
