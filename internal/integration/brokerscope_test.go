//go:build integration

package integration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	amqpdriver "github.com/rabbitmq/amqp091-go"

	"github.com/andersonten/simcitadel/internal/config"
	"github.com/andersonten/simcitadel/internal/runner"
)

// This file holds the acceptance of issues 14 and 15. A reset empties the
// queues of one environment only, and two environments on one vhost keep their
// locks and their unroutable messages apart.

// brokerAdmin calls the management API of a test broker as the guest user that
// the RabbitMQ module creates.
type brokerAdmin struct {
	t       *testing.T
	httpURL string
}

// do sends one management request and fails the test on a status outside 2xx.
func (b brokerAdmin) do(method, path string, body string) {
	b.t.Helper()

	var reader io.Reader
	if body != "" {
		reader = bytes.NewReader([]byte(body))
	}
	req, err := http.NewRequest(method, strings.TrimRight(b.httpURL, "/")+path, reader)
	if err != nil {
		b.t.Fatalf("build %s %s: %v", method, path, err)
	}
	req.SetBasicAuth("guest", "guest")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Fatalf("send %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		detail, _ := io.ReadAll(resp.Body)
		b.t.Fatalf("%s %s returned status %d: %s", method, path, resp.StatusCode, detail)
	}
}

// createVHost creates a vhost and gives the guest user full permission on it.
func (b brokerAdmin) createVHost(vhost string) {
	b.t.Helper()
	escaped := url.PathEscape(vhost)
	b.do(http.MethodPut, "/api/vhosts/"+escaped, "")
	b.do(http.MethodPut, "/api/permissions/"+escaped+"/guest", `{"configure":".*","write":".*","read":".*"}`)
}

// applyAlternateExchange applies the policy of SDD section 7.4 for one
// environment, with a pattern that covers only the exchanges of that
// environment.
func (b brokerAdmin) applyAlternateExchange(vhost, policy, pattern, alternateExchange string) {
	b.t.Helper()
	body := fmt.Sprintf(`{"pattern":%q,"apply-to":"exchanges","priority":0,"definition":{"alternate-exchange":%q}}`,
		pattern, alternateExchange)
	b.do(http.MethodPut, "/api/policies/"+url.PathEscape(vhost)+"/"+url.PathEscape(policy), body)
}

// vhostURL returns the AMQP URL of the test broker for one vhost.
func vhostURL(t *testing.T, amqpURL, vhost string) string {
	t.Helper()
	parsed, err := url.Parse(amqpURL)
	if err != nil {
		t.Fatalf("parse AMQP URL: %v", err)
	}
	parsed.Path = "/" + vhost
	parsed.RawPath = "/" + url.PathEscape(vhost)
	return parsed.String()
}

// fillQueue declares a durable queue and puts one message on it through the
// default exchange.
func fillQueue(t *testing.T, ch *amqpdriver.Channel, queue string) {
	t.Helper()
	if _, err := ch.QueueDeclare(queue, true, false, false, false, nil); err != nil {
		t.Fatalf("declare queue %s: %v", queue, err)
	}
	err := ch.PublishWithContext(context.Background(), "", queue, true, false, amqpdriver.Publishing{Body: []byte("{}")})
	if err != nil {
		t.Fatalf("publish to %s: %v", queue, err)
	}
	waitFor(t, "queue "+queue+" holds its message", func() bool {
		return queueDepth(t, ch, queue) == 1
	})
}

// scopedEnvironment returns the configuration of one environment whose broker
// is the test broker in the vhost that amqpURL names.
func scopedEnvironment(name, amqpURL, httpURL, namePrefix, queuePrefix string) *config.CitadelConfig {
	return &config.CitadelConfig{
		Version:     1,
		Environment: config.EnvironmentConfig{Name: name, NamePrefix: namePrefix},
		Reset:       config.ResetConfig{QueuePrefix: queuePrefix},
		Targets: config.TargetsConfig{
			RabbitMQ: &config.RabbitMQTarget{AMQPURL: amqpURL, ManagementURL: httpURL},
		},
	}
}

// TestReset_RunAgainstVHostA_LeavesVHostBUntouched is the first acceptance of
// issue 14.
func TestReset_RunAgainstVHostA_LeavesVHostBUntouched(t *testing.T) {
	amqpURL, httpURL := startRabbitWithManagement(t)
	admin := brokerAdmin{t: t, httpURL: httpURL}
	admin.createVHost("team-a")
	admin.createVHost("team-b")

	urlA := vhostURL(t, amqpURL, "team-a")
	urlB := vhostURL(t, amqpURL, "team-b")
	chA := channel(t, dial(t, urlA))
	chB := channel(t, dial(t, urlB))
	chDefault := channel(t, dial(t, amqpURL))

	fillQueue(t, chA, "app.inbox")
	fillQueue(t, chB, "app.inbox")
	fillQueue(t, chDefault, "app.inbox")

	cfg := scopedEnvironment("team-a", urlA, httpURL, "", "")
	if err := runner.Reset(context.Background(), cfg, "run-vhost-a", &http.Client{Timeout: 10 * time.Second}, nil); err != nil {
		t.Fatalf("reset of vhost team-a: %v", err)
	}

	waitFor(t, "app.inbox of vhost team-a reports depth 0", func() bool {
		return queueDepth(t, chA, "app.inbox") == 0
	})
	if got := queueDepth(t, chB, "app.inbox"); got != 1 {
		t.Errorf("app.inbox of vhost team-b holds %d message(s) after the reset of team-a, want 1", got)
	}
	if got := queueDepth(t, chDefault, "app.inbox"); got != 1 {
		t.Errorf("app.inbox of vhost / holds %d message(s) after the reset of team-a, want 1", got)
	}
}

// TestReset_QueuePrefix_KeepsTheMessagesOfOtherQueues is the second acceptance
// of issue 14: on a shared vhost, a queue without the prefix keeps its messages.
func TestReset_QueuePrefix_KeepsTheMessagesOfOtherQueues(t *testing.T) {
	amqpURL, httpURL := startRabbitWithManagement(t)
	ch := channel(t, dial(t, amqpURL))

	fillQueue(t, ch, "team-a.inbox")
	fillQueue(t, ch, "team-b.inbox")
	fillQueue(t, ch, "ca.unroutable")
	fillQueue(t, ch, "cb.unroutable")

	cfg := scopedEnvironment("team-a", amqpURL, httpURL, "ca.", "team-a.")
	if err := runner.Reset(context.Background(), cfg, "run-prefix", &http.Client{Timeout: 10 * time.Second}, nil); err != nil {
		t.Fatalf("reset with a queue prefix: %v", err)
	}

	for _, queue := range []string{"team-a.inbox", "ca.unroutable"} {
		waitFor(t, queue+" reports depth 0", func() bool {
			return queueDepth(t, ch, queue) == 0
		})
	}
	for _, queue := range []string{"team-b.inbox", "cb.unroutable"} {
		if got := queueDepth(t, ch, queue); got != 1 {
			t.Errorf("%s holds %d message(s) after the reset of team-a, want 1", queue, got)
		}
	}
}

// TestEnvironments_SharedVHostWithTwoPrefixes_KeepLocksAndUnroutablesApart is
// the acceptance of issue 15.
func TestEnvironments_SharedVHostWithTwoPrefixes_KeepLocksAndUnroutablesApart(t *testing.T) {
	amqpURL, httpURL := startRabbitWithManagement(t)
	admin := brokerAdmin{t: t, httpURL: httpURL}
	ctx := context.Background()
	client := &http.Client{Timeout: 10 * time.Second}

	envA := scopedEnvironment("a", amqpURL, httpURL, "ca.", "a.")
	envB := scopedEnvironment("b", amqpURL, httpURL, "cb.", "b.")

	lockA, err := runner.AcquireLock(ctx, amqpURL, "ca.", "a")
	if err != nil {
		t.Fatalf("environment a cannot take its lock: %v", err)
	}
	t.Cleanup(func() { _ = lockA.Release() })
	lockB, err := runner.AcquireLock(ctx, amqpURL, "cb.", "b")
	if err != nil {
		t.Fatalf("environment b cannot take its lock while a holds its own: %v", err)
	}
	t.Cleanup(func() { _ = lockB.Release() })

	_, err = runner.AcquireLock(ctx, amqpURL, "ca.", "a")
	var held *runner.LockHeldError
	if !errors.As(err, &held) {
		t.Fatalf("a second run of environment a got %v, want a LockHeldError", err)
	}

	ch := channel(t, dial(t, amqpURL))
	for _, prefix := range []string{"ca.", "cb."} {
		if err := ch.ExchangeDeclare(prefix+"unroutable.ae", "fanout", true, false, false, false, nil); err != nil {
			t.Fatalf("declare %sunroutable.ae: %v", prefix, err)
		}
		if _, err := ch.QueueDeclare(prefix+"unroutable", true, false, false, false, nil); err != nil {
			t.Fatalf("declare %sunroutable: %v", prefix, err)
		}
		if err := ch.QueueBind(prefix+"unroutable", "", prefix+"unroutable.ae", false, nil); err != nil {
			t.Fatalf("bind %sunroutable: %v", prefix, err)
		}
	}
	admin.applyAlternateExchange("/", "ca-alternate-exchange", `^public\.a\.`, "ca.unroutable.ae")
	admin.applyAlternateExchange("/", "cb-alternate-exchange", `^public\.b\.`, "cb.unroutable.ae")

	const spied, exchange = "public.b.Article.v1", "public.b.Orphan.v1"
	for _, name := range []string{spied, exchange} {
		if err := ch.ExchangeDeclare(name, "topic", true, false, false, false, nil); err != nil {
			t.Fatalf("declare %s: %v", name, err)
		}
	}

	// The spy queue of environment b carries its prefix, so the capture service
	// of b binds a queue that environment a never purges.
	startPrefixedCaptureService(t, amqpURL, "cb.", spied)
	if _, err := ch.QueueDeclarePassive("cb.spy."+spied, true, false, false, false, nil); err != nil {
		t.Fatalf("the capture service of b declared no queue cb.spy.%s: %v", spied, err)
	}

	// The spy queue binds with "#", so the unroutable message goes to an
	// exchange without a spy. The policy applies asynchronously, and a message
	// published before the exchange carries it is dropped, so the publish
	// repeats until the check of b sees one.
	waitFor(t, "environment b reports its unroutable message", func() bool {
		if err := ch.PublishWithContext(ctx, exchange, "no.binding", false, false, amqpdriver.Publishing{Body: []byte("{}")}); err != nil {
			t.Fatalf("publish an unroutable message: %v", err)
		}
		return runner.CheckUnroutableDepth(ctx, envB, client) != nil
	})

	failure := runner.CheckUnroutableDepth(ctx, envB, client)
	if !strings.Contains(failure.Error(), "cb.unroutable") || !strings.Contains(failure.Error(), exchange) {
		t.Errorf("the failure of b does not name its queue and the exchange: %v", failure)
	}
	if err := runner.CheckUnroutableDepth(ctx, envA, client); err != nil {
		t.Errorf("environment a reports the unroutable messages of b: %v", err)
	}
}
