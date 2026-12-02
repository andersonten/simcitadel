package config

import (
	"testing"

	amqpdriver "github.com/rabbitmq/amqp091-go"
)

// TestRabbitMQTarget_VHost_FollowsThePathOfAmqpURL holds SDD section 5.1: the
// vhost of every management call comes from the path of amqpUrl. The lock and
// every AMQP connection already use that vhost through the driver, so each
// case also holds the result equal to the vhost that the driver derives.
func TestRabbitMQTarget_VHost_FollowsThePathOfAmqpURL(t *testing.T) {
	cases := []struct {
		name    string
		amqpURL string
		want    string
	}{
		{"no path", "amqp://u:p@broker:5672", "/"},
		{"a bare slash", "amqp://u:p@broker:5672/", "/"},
		{"the escaped default", "amqp://u:p@broker:5672/%2F", "/"},
		{"a named vhost", "amqp://u:p@broker:5672/team-a", "team-a"},
		{"an escaped vhost with a slash", "amqp://u:p@broker:5672/team%2Fa", "team/a"},
		{"a vhost with an escaped space", "amqp://u:p@broker:5672/pr%20123", "pr 123"},
		{"a query after the vhost", "amqp://u:p@broker:5672/team-a?heartbeat=10", "team-a"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := &RabbitMQTarget{AMQPURL: tc.amqpURL}
			if got := target.VHost(); got != tc.want {
				t.Errorf("VHost() = %q, want %q", got, tc.want)
			}

			uri, err := amqpdriver.ParseURI(tc.amqpURL)
			if err != nil {
				t.Fatalf("the driver cannot parse %q: %v", tc.amqpURL, err)
			}
			if uri.Vhost != tc.want {
				t.Errorf("the driver connects to vhost %q, and VHost() gives %q, so the lock and the reset use different vhosts", uri.Vhost, tc.want)
			}
		})
	}
}

// TestRabbitMQTarget_VHost_NilTarget_IsTheDefault keeps a caller without a
// broker target on the default vhost rather than a panic.
func TestRabbitMQTarget_VHost_NilTarget_IsTheDefault(t *testing.T) {
	var target *RabbitMQTarget
	if got := target.VHost(); got != "/" {
		t.Errorf("VHost() of a nil target = %q, want /", got)
	}
}

// TestEnvironmentConfig_NamePrefixOrDefault_FallsBackToCitadel holds the
// default of environment.namePrefix in SDD section 5.1.
func TestEnvironmentConfig_NamePrefixOrDefault_FallsBackToCitadel(t *testing.T) {
	cases := []struct {
		name   string
		prefix string
		want   string
	}{
		{"unset", "", "citadel."},
		{"set", "team-a.", "team-a."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := EnvironmentConfig{Name: "local", NamePrefix: tc.prefix}
			if got := env.NamePrefixOrDefault(); got != tc.want {
				t.Errorf("NamePrefixOrDefault() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestLoad_BrokerScopeKeys_ReachTheConfig proves that environment.namePrefix
// and reset.queuePrefix pass the unknown-key check and decode.
func TestLoad_BrokerScopeKeys_ReachTheConfig(t *testing.T) {
	cfg, err := Load(writeConfig(t, `version: 1
environment:
  name: pr-123
  namePrefix: pr-123.citadel.
reset:
  queuePrefix: pr-123.
`))
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if got := cfg.Environment.NamePrefixOrDefault(); got != "pr-123.citadel." {
		t.Errorf("namePrefix = %q, want pr-123.citadel.", got)
	}
	if got := cfg.Reset.QueuePrefix; got != "pr-123." {
		t.Errorf("reset.queuePrefix = %q, want pr-123.", got)
	}
}

// TestLoad_UnknownResetKey_IsRejected holds rule 4 of SDD section 5.2 for the
// new block.
func TestLoad_UnknownResetKey_IsRejected(t *testing.T) {
	_, err := Load(writeConfig(t, `version: 1
environment:
  name: local
reset:
  queuePrefx: app.
`))
	if err == nil {
		t.Fatal("a misspelt reset key loaded, want an error")
	}
}
