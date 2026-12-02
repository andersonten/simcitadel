package amqp

import "testing"

// TestNames_Prefix_PrefixesEveryCitadelObject holds SDD section 7.2: the
// environment name prefix leads the name of every object that Citadel owns.
func TestNames_Prefix_PrefixesEveryCitadelObject(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"spy queue, default prefix", SpyQueueName("citadel.", "public.orchestration-engine.Article.v1"), "citadel.spy.public.orchestration-engine.Article.v1"},
		{"spy queue, simple exchange", SpyQueueName("citadel.", "simple"), "citadel.spy.simple"},
		{"spy queue, custom prefix", SpyQueueName("team-a.", "a.b.c"), "team-a.spy.a.b.c"},
		{"lock, default prefix", LockQueueName("citadel."), "citadel.lock"},
		{"lock, custom prefix", LockQueueName("team-a."), "team-a.lock"},
		{"unroutable queue, default prefix", UnroutableQueueName("citadel."), "citadel.unroutable"},
		{"unroutable queue, custom prefix", UnroutableQueueName("team-a."), "team-a.unroutable"},
		{"alternate exchange, default prefix", UnroutableExchangeName("citadel."), "citadel.unroutable.ae"},
		{"alternate exchange, custom prefix", UnroutableExchangeName("team-a."), "team-a.unroutable.ae"},
		{"environment marker, default prefix", EnvironmentMarkerName("citadel.", "local"), "citadel.environment.local"},
		{"environment marker, custom prefix", EnvironmentMarkerName("team-a.", "pr-12"), "team-a.environment.pr-12"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Errorf("got %q, want %q", tc.got, tc.want)
			}
		})
	}
}

// TestIsCitadelQueue_Prefix_MatchesOnlyThisEnvironment keeps the queues of a
// second environment on the same vhost out of the Citadel-owned set.
func TestIsCitadelQueue_Prefix_MatchesOnlyThisEnvironment(t *testing.T) {
	cases := []struct {
		prefix string
		queue  string
		want   bool
	}{
		{"citadel.", "citadel.spy.public.a.v1", true},
		{"citadel.", "citadel.unroutable", true},
		{"citadel.", "app.inbox", false},
		{"team-a.", "team-a.unroutable", true},
		{"team-a.", "team-b.unroutable", false},
		{"team-a.", "citadel.unroutable", false},
	}
	for _, tc := range cases {
		t.Run(tc.prefix+tc.queue, func(t *testing.T) {
			if got := IsCitadelQueue(tc.prefix, tc.queue); got != tc.want {
				t.Errorf("IsCitadelQueue(%q, %q) = %v, want %v", tc.prefix, tc.queue, got, tc.want)
			}
		})
	}
}

// TestResetScope_Purges_SelectsTheQueuesOfOneEnvironment holds step 3 of SDD
// section 4.9. Without a queue prefix, reset purges every queue of the vhost.
// With one, it purges the queues that carry it and the Citadel-owned queues of
// this environment. It never purges the lock queue.
func TestResetScope_Purges_SelectsTheQueuesOfOneEnvironment(t *testing.T) {
	cases := []struct {
		name  string
		scope ResetScope
		queue string
		want  bool
	}{
		{"whole vhost, app queue", ResetScope{NamePrefix: "citadel."}, "app.inbox", true},
		{"whole vhost, spy queue", ResetScope{NamePrefix: "citadel."}, "citadel.spy.public.a.v1", true},
		{"whole vhost, unroutable queue", ResetScope{NamePrefix: "citadel."}, "citadel.unroutable", true},
		{"whole vhost, lock queue", ResetScope{NamePrefix: "citadel."}, "citadel.lock", false},
		{"queue prefix, matching app queue", ResetScope{NamePrefix: "team-a.citadel.", QueuePrefix: "team-a."}, "team-a.inbox", true},
		{"queue prefix, foreign app queue", ResetScope{NamePrefix: "team-a.citadel.", QueuePrefix: "team-a."}, "team-b.inbox", false},
		{"queue prefix, own spy queue", ResetScope{NamePrefix: "ca.", QueuePrefix: "team-a."}, "ca.spy.public.a.v1", true},
		{"queue prefix, own unroutable queue", ResetScope{NamePrefix: "ca.", QueuePrefix: "team-a."}, "ca.unroutable", true},
		{"queue prefix, foreign unroutable queue", ResetScope{NamePrefix: "ca.", QueuePrefix: "team-a."}, "cb.unroutable", false},
		{"queue prefix, own lock queue", ResetScope{NamePrefix: "ca.", QueuePrefix: "team-a."}, "ca.lock", false},
		{"queue prefix equal to name prefix, lock queue", ResetScope{NamePrefix: "team-a.", QueuePrefix: "team-a."}, "team-a.lock", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.scope.Purges(tc.queue); got != tc.want {
				t.Errorf("Purges(%q) = %v, want %v", tc.queue, got, tc.want)
			}
		})
	}
}

// TestResetScope_IsAppQueue_ExcludesCitadelAndForeignQueues holds the
// unconsumed-depth check of SDD section 4.11. It reads the same scope as the
// reset, and it never counts a Citadel-owned queue.
func TestResetScope_IsAppQueue_ExcludesCitadelAndForeignQueues(t *testing.T) {
	cases := []struct {
		name  string
		scope ResetScope
		queue string
		want  bool
	}{
		{"whole vhost, app queue", ResetScope{NamePrefix: "citadel."}, "app.inbox", true},
		{"whole vhost, spy queue", ResetScope{NamePrefix: "citadel."}, "citadel.spy.a", false},
		{"whole vhost, lock queue", ResetScope{NamePrefix: "citadel."}, "citadel.lock", false},
		{"queue prefix, own app queue", ResetScope{NamePrefix: "citadel.", QueuePrefix: "team-a."}, "team-a.inbox", true},
		{"queue prefix, foreign app queue", ResetScope{NamePrefix: "citadel.", QueuePrefix: "team-a."}, "team-b.inbox", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.scope.IsAppQueue(tc.queue); got != tc.want {
				t.Errorf("IsAppQueue(%q) = %v, want %v", tc.queue, got, tc.want)
			}
		})
	}
}
