//go:build integration

package integration

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	amqpdriver "github.com/rabbitmq/amqp091-go"

	"github.com/andersonten/simcitadel/internal/config"
	"github.com/andersonten/simcitadel/internal/db"
	"github.com/andersonten/simcitadel/internal/runner"
)

// This file holds the acceptance of issue 19. A run against a target that
// lacks its marker, or under a denied name, exits 2 before the reset touches a
// queue or a table. A fully marked environment runs.

// guardScenario truncates the inbox, so the run checks the app-db marker too.
const guardScenario = `name: reset-guard
reset:
  truncate:
    - inbox
steps:
  - name: let the reset run
    type: wait
    duration: 10ms
    reason: the scenario exists to drive the reset
`

// guardState is what one case of the guard test puts in place before the run.
type guardState struct {
	name          string
	brokerMarker  bool
	markerTable   bool
	markerRowName string
	wantCode      int
	wantLog       string
}

// TestRun_ResetGuard_RefusesBeforeAnyPurge drives the whole run lifecycle of SDD
// section 4.2 against a real broker and a real database. Each refused case must
// leave the queue message and the inbox row in place.
func TestRun_ResetGuard_RefusesBeforeAnyPurge(t *testing.T) {
	amqpURL, httpURL := startRabbitWithManagement(t)
	dsn := startPostgres(t)
	ctx := context.Background()

	handle, err := db.Open(ctx, "postgres", dsn)
	if err != nil {
		t.Fatalf("open the app database: %v", err)
	}
	t.Cleanup(func() { _ = handle.Close() })
	execSQL(t, handle, "CREATE TABLE inbox (message_id text PRIMARY KEY)")

	ch := channel(t, dial(t, amqpURL))
	// The end-of-run check of SDD section 4.11 reads the unroutable queue.
	if _, err := ch.QueueDeclare(config.DefaultNamePrefix+"unroutable", true, false, false, false, nil); err != nil {
		t.Fatalf("declare the unroutable queue: %v", err)
	}

	scenarioPath := filepath.Join(t.TempDir(), "reset-guard.yaml")
	if err := os.WriteFile(scenarioPath, []byte(guardScenario), 0o600); err != nil {
		t.Fatalf("write the scenario: %v", err)
	}

	cases := []guardState{
		{
			name:          "an absent broker marker",
			markerTable:   true,
			markerRowName: "guard",
			wantCode:      runner.ExitInvalidInput,
			wantLog:       "rabbitmq: exchange citadel.environment.guard is absent in vhost /",
		},
		{
			name:         "an absent app-db marker",
			brokerMarker: true,
			wantCode:     runner.ExitInvalidInput,
			wantLog:      "app-db: table citadel_environment is absent or unreadable",
		},
		{
			name:          "the app-db marker of another environment",
			brokerMarker:  true,
			markerTable:   true,
			markerRowName: "other",
			wantCode:      runner.ExitInvalidInput,
			wantLog:       `app-db: table citadel_environment holds no row with name \"guard\"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prepareGuardState(t, ch, handle, "guard", tc)
			code, logs := runGuarded(t, "guard", amqpURL, httpURL, dsn, scenarioPath)

			if code != tc.wantCode {
				t.Fatalf("exit = %d, want %d\nlogs:\n%s", code, tc.wantCode, logs)
			}
			if !strings.Contains(logs, tc.wantLog) {
				t.Errorf("the logs do not name %q:\n%s", tc.wantLog, logs)
			}
			requireUntouched(t, ch, handle)
		})
	}

	t.Run("a denied name", func(t *testing.T) {
		prepareGuardState(t, ch, handle, "guard-prod", guardState{brokerMarker: true, markerTable: true, markerRowName: "guard-prod"})
		code, logs := runGuarded(t, "guard-prod", amqpURL, httpURL, dsn, scenarioPath)

		if code != runner.ExitInvalidInput {
			t.Fatalf("exit = %d, want %d\nlogs:\n%s", code, runner.ExitInvalidInput, logs)
		}
		if !strings.Contains(logs, "production denylist") {
			t.Errorf("the logs do not name the denylist:\n%s", logs)
		}
		requireUntouched(t, ch, handle)
	})

	t.Run("a fully marked environment", func(t *testing.T) {
		prepareGuardState(t, ch, handle, "guard", guardState{brokerMarker: true, markerTable: true, markerRowName: "guard"})
		code, logs := runGuarded(t, "guard", amqpURL, httpURL, dsn, scenarioPath)

		if code != runner.ExitSuccess {
			t.Fatalf("exit = %d, want %d\nlogs:\n%s", code, runner.ExitSuccess, logs)
		}
		if got := queueDepth(t, ch, "app.inbox"); got != 0 {
			t.Errorf("app.inbox holds %d message(s) after the reset, want 0", got)
		}
		if got := inboxRows(t, handle); got != 0 {
			t.Errorf("inbox holds %d row(s) after the reset, want 0", got)
		}
	})
}

// prepareGuardState puts one message on app.inbox, one row in the inbox, and
// the markers that the case names.
func prepareGuardState(t *testing.T, ch *amqpdriver.Channel, handle *sql.DB, environment string, state guardState) {
	t.Helper()

	if _, err := ch.QueueDeclare("app.inbox", true, false, false, false, nil); err != nil {
		t.Fatalf("declare app.inbox: %v", err)
	}
	if _, err := ch.QueuePurge("app.inbox", false); err != nil {
		t.Fatalf("purge app.inbox: %v", err)
	}
	fillQueue(t, ch, "app.inbox")
	execSQL(t, handle, "TRUNCATE TABLE inbox")
	execSQL(t, handle, "INSERT INTO inbox (message_id) VALUES ('m-1')")

	marker := config.DefaultNamePrefix + "environment." + environment
	if err := ch.ExchangeDelete(marker, false, false); err != nil {
		t.Fatalf("delete exchange %s: %v", marker, err)
	}
	if state.brokerMarker {
		if err := ch.ExchangeDeclare(marker, "fanout", true, false, false, false, nil); err != nil {
			t.Fatalf("declare exchange %s: %v", marker, err)
		}
	}

	execSQL(t, handle, "DROP TABLE IF EXISTS citadel_environment")
	if state.markerTable {
		execSQL(t, handle, "CREATE TABLE citadel_environment (name text PRIMARY KEY)")
		if state.markerRowName != "" {
			if _, err := handle.Exec("INSERT INTO citadel_environment (name) VALUES ($1)", state.markerRowName); err != nil {
				t.Fatalf("insert the marker row: %v", err)
			}
		}
	}
}

// runGuarded runs the guard scenario as environment and returns the exit code
// with the log lines of the run.
func runGuarded(t *testing.T, environment, amqpURL, httpURL, dsn, scenarioPath string) (int, string) {
	t.Helper()

	var logs bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(orig) })

	cfg := &config.CitadelConfig{
		Version:     1,
		Environment: config.EnvironmentConfig{Name: environment, AllowReset: true},
		Targets: config.TargetsConfig{
			RabbitMQ: &config.RabbitMQTarget{AMQPURL: amqpURL, ManagementURL: httpURL},
			AppDB:    &config.DatabaseTarget{Driver: "postgres", DSN: dsn},
		},
	}
	code := runner.Run(context.Background(), runner.RunConfig{
		ScenarioPaths: []string{scenarioPath},
		Config:        cfg,
		Output:        "json",
	})
	return code, logs.String()
}

// requireUntouched fails the test when the reset reached the queue or the table.
func requireUntouched(t *testing.T, ch *amqpdriver.Channel, handle *sql.DB) {
	t.Helper()
	if got := queueDepth(t, ch, "app.inbox"); got != 1 {
		t.Errorf("app.inbox holds %d message(s) after a refused run, want 1", got)
	}
	if got := inboxRows(t, handle); got != 1 {
		t.Errorf("inbox holds %d row(s) after a refused run, want 1", got)
	}
}

// inboxRows counts the rows of the inbox table.
func inboxRows(t *testing.T, handle *sql.DB) int {
	t.Helper()
	var count int
	if err := handle.QueryRow("SELECT COUNT(*) FROM inbox").Scan(&count); err != nil {
		t.Fatalf("count the inbox rows: %v", err)
	}
	return count
}

// execSQL runs one statement and fails the test on an error.
func execSQL(t *testing.T, handle *sql.DB, statement string) {
	t.Helper()
	if _, err := handle.Exec(statement); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}
