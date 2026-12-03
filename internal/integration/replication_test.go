//go:build integration

package integration

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/andersonten/simcitadel/internal/config"
	citadeldb "github.com/andersonten/simcitadel/internal/db"
	"github.com/andersonten/simcitadel/internal/diagnostics"
)

// TestDoctor_PlatformDatabase_NamesEachMissingReplicationSetting holds the
// acceptance of issue 21. A platform database runs with wal_level=replica and
// gives the application a role with no REPLICATION, and doctor names both
// settings and the missing slot.
func TestDoctor_PlatformDatabase_NamesEachMissingReplicationSetting(t *testing.T) {
	ctx := context.Background()
	adminDSN := startPostgres(t)

	admin, err := citadeldb.Open(ctx, "postgres", adminDSN)
	if err != nil {
		t.Fatalf("open the admin connection: %v", err)
	}
	defer admin.Close()
	if _, err := admin.ExecContext(ctx, `CREATE ROLE app_user LOGIN PASSWORD 'app_password'`); err != nil {
		t.Fatalf("create the application role: %v", err)
	}

	appDSN, err := url.Parse(adminDSN)
	if err != nil {
		t.Fatalf("parse the admin DSN: %v", err)
	}
	appDSN.User = url.UserPassword("app_user", "app_password")

	cfg := &config.CitadelConfig{
		Version:     1,
		Environment: config.EnvironmentConfig{Name: "integration"},
		Targets: config.TargetsConfig{
			AppDB:          &config.DatabaseTarget{Driver: "postgres", DSN: appDSN.String()},
			DebeziumOutbox: &config.DebeziumOutboxTarget{URL: "http://127.0.0.1:1"},
		},
	}

	results := make(map[string]diagnostics.CheckResult)
	for _, r := range diagnostics.RunDoctor(ctx, cfg) {
		results[r.Name] = r
	}

	for name, want := range map[string]string{
		"postgres-wal-level":        "wal_level=replica",
		"postgres-replication-role": "app_user",
		"replication-slot-present":  "pe_outbox_slot",
	} {
		got, ok := results[name]
		if !ok {
			t.Errorf("doctor reports no check %s", name)
			continue
		}
		if got.Status != "fail" {
			t.Errorf("check %s: status = %q, want fail, message %q", name, got.Status, got.Message)
			continue
		}
		if !strings.Contains(got.Message, want) {
			t.Errorf("check %s: message %q does not name %q", name, got.Message, want)
		}
	}
}
