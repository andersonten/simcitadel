package runner

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"

	citadelamqp "github.com/andersonten/simcitadel/internal/amqp"
	"github.com/andersonten/simcitadel/internal/config"
	"github.com/andersonten/simcitadel/internal/db"
	"github.com/andersonten/simcitadel/internal/scenario"
)

// OverrideDenylistFlag is the command line flag that lifts the name denylist of
// SDD section 4.9. It does not lift the opt-in or the markers.
const OverrideDenylistFlag = "i-know-this-is-not-prod"

// CheckResetPolicy holds the two rules of the reset guard of SDD section 4.9
// that need no target: the opt-in and the name denylist. Each failure is
// invalid input, because the configuration names the wrong environment.
func CheckResetPolicy(env config.EnvironmentConfig, overrideDenylist bool) error {
	if !env.AllowReset {
		return &InvalidInputError{Msg: fmt.Sprintf(
			"environment %q does not allow a reset: set environment.allowReset: true in the configuration of a test environment",
			env.Name)}
	}
	if token, denied := env.DeniedNameToken(); denied {
		if overrideDenylist {
			slog.Warn("the name denylist is overridden", "environment", env.Name, "token", token)
			return nil
		}
		return &InvalidInputError{Msg: fmt.Sprintf(
			"environment.name %q contains the token %q of the production denylist: rename the environment, or pass --%s if the name misleads",
			env.Name, token, OverrideDenylistFlag)}
	}
	return nil
}

// CheckEnvironmentMarkers holds the markers of the reset guard of SDD section
// 4.9. The broker marker is always checked. The app-db marker is checked when
// checkAppDB is true, because only a truncate changes the application database.
// An absent marker is invalid input and names its target. A target that answers
// with an error is an environment problem.
func CheckEnvironmentMarkers(ctx context.Context, cfg *config.CitadelConfig, client *http.Client, databases map[string]*sql.DB, checkAppDB bool) error {
	if err := checkBrokerMarker(ctx, cfg, client); err != nil {
		return err
	}
	if !checkAppDB {
		return nil
	}
	// A truncate without a connected app-db fails the reset at exit 3 before
	// any table changes, so no data is at risk here.
	handle := databases[defaultDatabaseTarget]
	if handle == nil || cfg.Targets.AppDB == nil {
		return nil
	}
	return checkAppDBMarker(ctx, cfg.Targets.AppDB, handle, cfg.Environment.Name)
}

// checkBrokerMarker reads the marker exchange in the vhost of amqpUrl.
func checkBrokerMarker(ctx context.Context, cfg *config.CitadelConfig, client *http.Client) error {
	mgmt := managementFor(cfg.Targets.RabbitMQ)
	name := citadelamqp.EnvironmentMarkerName(cfg.Environment.NamePrefixOrDefault(), cfg.Environment.Name)

	req, err := mgmt.request(ctx, http.MethodGet, mgmt.exchangesPath()+"/"+url.PathEscape(name), nil)
	if err != nil {
		return &EnvironmentError{Msg: fmt.Sprintf("rabbitmq: build the marker request: %v", err)}
	}
	resp, err := client.Do(req)
	if err != nil {
		return &EnvironmentError{Msg: fmt.Sprintf("rabbitmq: read exchange %s: %v", name, err)}
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		slog.Info("environment marker found", "target", "rabbitmq", "exchange", name, "vhost", mgmt.vhost)
		return nil
	case http.StatusNotFound:
		return &InvalidInputError{Msg: fmt.Sprintf("rabbitmq: exchange %s is absent in vhost %s", name, mgmt.vhost)}
	default:
		return &EnvironmentError{Msg: fmt.Sprintf("rabbitmq: read exchange %s returned status %d", name, resp.StatusCode)}
	}
}

// checkAppDBMarker reads the marker row in the application database. A query
// that fails runs after the preflight proved the database answers, so the
// usual cause is an absent table, and the failure is invalid input.
func checkAppDBMarker(ctx context.Context, target *config.DatabaseTarget, handle *sql.DB, environment string) error {
	dialect, err := db.DialectOf(target.Driver)
	if err != nil {
		return &InvalidInputError{Msg: fmt.Sprintf("app-db: %v", err)}
	}
	found, err := db.HasEnvironmentMarker(ctx, handle, dialect, environment)
	if err != nil {
		return &InvalidInputError{Msg: fmt.Sprintf("app-db: table %s is absent or unreadable: %v", db.EnvironmentMarkerTable, err)}
	}
	if !found {
		return &InvalidInputError{Msg: fmt.Sprintf("app-db: table %s holds no row with name %q", db.EnvironmentMarkerTable, environment)}
	}
	slog.Info("environment marker found", "target", "app-db", "table", db.EnvironmentMarkerTable)
	return nil
}

// anyTruncate reports whether a scenario of the run truncates a table.
func anyTruncate(scenarios []*scenario.Scenario) bool {
	for _, sc := range scenarios {
		if sc != nil && sc.Reset != nil && len(sc.Reset.Truncate) > 0 {
			return true
		}
	}
	return false
}
