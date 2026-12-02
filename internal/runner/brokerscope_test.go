package runner

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/andersonten/simcitadel/internal/config"
)

// vhostBroker is a management API fake that holds queues in more than one
// vhost. It answers on the escaped paths of the real API, so a call that names
// the wrong vhost, or no vhost, reaches no queue.
type vhostBroker struct {
	mu     sync.Mutex
	queues map[string]map[string]int
	purged []string
	paths  []string
}

func newVHostBroker(t *testing.T, queues map[string]map[string]int) (*vhostBroker, *httptest.Server) {
	t.Helper()
	b := &vhostBroker{queues: queues}
	srv := httptest.NewServer(http.HandlerFunc(b.serve))
	t.Cleanup(srv.Close)
	return b, srv
}

func (b *vhostBroker) serve(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()

	path := r.URL.EscapedPath()
	b.paths = append(b.paths, r.Method+" "+path)

	parts := strings.Split(strings.TrimPrefix(path, "/api/"), "/")
	if len(parts) < 2 || parts[0] != "queues" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	vhost, err := url.PathUnescape(parts[1])
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	queues, ok := b.queues[vhost]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	switch {
	case len(parts) == 2 && r.Method == http.MethodGet:
		names := make([]string, 0, len(queues))
		for name := range queues {
			names = append(names, name)
		}
		slices.Sort(names)
		entries := make([]string, 0, len(names))
		for _, name := range names {
			entries = append(entries, fmt.Sprintf(`{"name":%q,"messages":%d}`, name, queues[name]))
		}
		_, _ = w.Write([]byte("[" + strings.Join(entries, ",") + "]"))
	case len(parts) == 3 && r.Method == http.MethodGet:
		name, _ := url.PathUnescape(parts[2])
		depth, ok := queues[name]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprintf(w, `{"name":%q,"messages":%d}`, name, depth)
	case len(parts) == 4 && parts[3] == "contents" && r.Method == http.MethodDelete:
		name, _ := url.PathUnescape(parts[2])
		if _, ok := queues[name]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		queues[name] = 0
		b.purged = append(b.purged, vhost+"|"+name)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (b *vhostBroker) purgedQueues() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.purged)
}

func (b *vhostBroker) requestPaths() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.paths)
}

// scopedConfig returns a config whose broker lives at the fake, in the vhost
// that the path of amqpUrl names.
func scopedConfig(srv *httptest.Server, amqpPath, namePrefix, queuePrefix string) *config.CitadelConfig {
	cfg := &config.CitadelConfig{}
	cfg.Environment = config.EnvironmentConfig{Name: "local", NamePrefix: namePrefix}
	cfg.Reset = config.ResetConfig{QueuePrefix: queuePrefix}
	cfg.Targets.RabbitMQ = &config.RabbitMQTarget{
		AMQPURL:       "amqp://u:p@broker:5672" + amqpPath,
		ManagementURL: srv.URL,
	}
	return cfg
}

// TestPurgeQueues_NamedVHost_PurgesOnlyThatVHost holds the acceptance of
// issue 14 at the unit level: a run against vhost A leaves vhost B untouched.
func TestPurgeQueues_NamedVHost_PurgesOnlyThatVHost(t *testing.T) {
	broker, srv := newVHostBroker(t, map[string]map[string]int{
		"team-a": {"app.inbox": 2, "citadel.unroutable": 1},
		"team-b": {"app.inbox": 5},
		"/":      {"shared.inbox": 3},
	})

	names, err := purgeQueues(context.Background(), scopedConfig(srv, "/team-a", "", ""), srv.Client())
	if err != nil {
		t.Fatalf("purge the queues: %v", err)
	}

	want := []string{"team-a|app.inbox", "team-a|citadel.unroutable"}
	if got := broker.purgedQueues(); !slices.Equal(got, want) {
		t.Errorf("purged %v, want %v", got, want)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"app.inbox", "citadel.unroutable"}) {
		t.Errorf("purgeQueues returned %v", names)
	}
	for _, p := range broker.requestPaths() {
		if !strings.Contains(p, "/api/queues/team-a") {
			t.Errorf("a management call left the vhost of amqpUrl: %s", p)
		}
	}
}

// TestPurgeQueues_DefaultVHost_TravelsEscaped holds the escape of the default
// vhost. The management API reads "/" in a path as a separator, so the vhost
// must travel as %2F.
func TestPurgeQueues_DefaultVHost_TravelsEscaped(t *testing.T) {
	broker, srv := newVHostBroker(t, map[string]map[string]int{
		"/":      {"app.inbox": 1},
		"team-b": {"app.inbox": 5},
	})

	if _, err := purgeQueues(context.Background(), scopedConfig(srv, "/", "", ""), srv.Client()); err != nil {
		t.Fatalf("purge the queues: %v", err)
	}
	if got := broker.purgedQueues(); !slices.Equal(got, []string{"/|app.inbox"}) {
		t.Errorf("purged %v, want only the default vhost queue", got)
	}
	paths := broker.requestPaths()
	if !slices.Contains(paths, "GET /api/queues/%2F") {
		t.Errorf("the queue list did not name the escaped default vhost: %v", paths)
	}
}

// TestPurgeQueues_QueuePrefix_KeepsForeignQueues holds the second acceptance
// of issue 14: with reset.queuePrefix set, a queue without the prefix keeps its
// messages, and the Citadel-owned queues of this environment are still purged.
func TestPurgeQueues_QueuePrefix_KeepsForeignQueues(t *testing.T) {
	broker, srv := newVHostBroker(t, map[string]map[string]int{
		"/": {
			"team-a.inbox":                 2,
			"team-b.inbox":                 4,
			"ca.spy.public.a.v1":           1,
			"ca.unroutable":                1,
			"ca.lock":                      0,
			"cb.unroutable":                3,
			"orchestration-engine.inbound": 6,
		},
	})

	names, err := purgeQueues(context.Background(), scopedConfig(srv, "/", "ca.", "team-a."), srv.Client())
	if err != nil {
		t.Fatalf("purge the queues: %v", err)
	}

	want := []string{"/|ca.spy.public.a.v1", "/|ca.unroutable", "/|team-a.inbox"}
	if got := broker.purgedQueues(); !slices.Equal(got, want) {
		t.Errorf("purged %v, want %v", got, want)
	}
	if len(names) != len(want) {
		t.Errorf("purgeQueues returned %v, want %d names", names, len(want))
	}
}

// TestCheckUnconsumedDepth_QueuePrefix_IgnoresOtherEnvironments holds SDD
// section 4.11: the unconsumed check reads the scope of the reset, so it does
// not report a queue of another environment.
func TestCheckUnconsumedDepth_QueuePrefix_IgnoresOtherEnvironments(t *testing.T) {
	_, srv := newVHostBroker(t, map[string]map[string]int{
		"shared": {"team-a.inbox": 0, "team-b.inbox": 9, "ca.spy.x": 4},
		"other":  {"team-a.stale": 7},
	})

	cfg := scopedConfig(srv, "/shared", "ca.", "team-a.")
	cfg.Defaults.StrictUnconsumed = true
	if err := checkUnconsumedDepth(context.Background(), cfg, srv.Client()); err != nil {
		t.Errorf("the check reported a queue outside the scope: %v", err)
	}

	cfg.Reset.QueuePrefix = ""
	err := checkUnconsumedDepth(context.Background(), cfg, srv.Client())
	if err == nil || !strings.Contains(err.Error(), "team-b.inbox") {
		t.Errorf("without a queue prefix the check must read the whole vhost, got %v", err)
	}
	if err != nil && strings.Contains(err.Error(), "team-a.stale") {
		t.Errorf("the check read a queue of another vhost: %v", err)
	}
}

// TestCheckUnroutableDepth_Prefix_ReadsTheQueueOfThisEnvironment holds the
// acceptance of issue 15: neither environment sees the unroutable messages of
// the other.
func TestCheckUnroutableDepth_Prefix_ReadsTheQueueOfThisEnvironment(t *testing.T) {
	broker, srv := newVHostBroker(t, map[string]map[string]int{
		"shared": {"ca.unroutable": 0, "cb.unroutable": 2},
	})

	cfg := scopedConfig(srv, "/shared", "ca.", "")
	if err := checkUnroutableDepth(context.Background(), cfg.Targets.RabbitMQ, "ca.", srv.Client()); err != nil {
		t.Errorf("environment ca reported the unroutable messages of cb: %v", err)
	}
	if !slices.Contains(broker.requestPaths(), "GET /api/queues/shared/ca.unroutable") {
		t.Errorf("the check did not read ca.unroutable in vhost shared: %v", broker.requestPaths())
	}
}

// TestCheckLockQueueDeclared_Prefix_ReadsTheLockOfThisEnvironment holds the
// preflight row of SDD section 4.10 for a prefixed lock in a named vhost.
func TestCheckLockQueueDeclared_Prefix_ReadsTheLockOfThisEnvironment(t *testing.T) {
	_, srv := newVHostBroker(t, map[string]map[string]int{
		"shared": {"cb.lock": 0},
	})

	cfg := scopedConfig(srv, "/shared", "ca.", "")
	err := checkLockQueueDeclared(context.Background(), srv.Client(), managementFor(cfg.Targets.RabbitMQ), "ca.lock")
	if err == nil || !strings.Contains(err.Error(), "ca.lock") {
		t.Errorf("the lock of another environment satisfied the check, got %v", err)
	}

	cfg = scopedConfig(srv, "/shared", "cb.", "")
	if err := checkLockQueueDeclared(context.Background(), srv.Client(), managementFor(cfg.Targets.RabbitMQ), "cb.lock"); err != nil {
		t.Errorf("the declared lock failed the check: %v", err)
	}
}
