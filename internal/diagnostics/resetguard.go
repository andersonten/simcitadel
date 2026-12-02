package diagnostics

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	citadelamqp "github.com/andersonten/simcitadel/internal/amqp"
	"github.com/andersonten/simcitadel/internal/config"
	"github.com/andersonten/simcitadel/internal/db"
)

// checkResetGuard reports the reset guard of SDD section 4.9: the opt-in, the
// denylist verdict, the markers it finds, and the targets that the reset
// touches. It fails on each rule that run and reset enforce for every run. The
// app-db marker is informational, because only a scenario with reset.truncate
// needs it and doctor reads no scenario.
func checkResetGuard(ctx context.Context, cfg *config.CitadelConfig) CheckResult {
	const name = "reset-guard"
	if cfg == nil || cfg.Targets.RabbitMQ == nil || cfg.Targets.RabbitMQ.ManagementURL == "" {
		return CheckResult{Name: name, Status: statusSkip, Message: "RabbitMQ management URL is not configured, so the broker marker cannot be read."}
	}

	var facts, problems, fixes []string
	env := cfg.Environment

	if env.AllowReset {
		facts = append(facts, "environment.allowReset is true.")
	} else {
		problems = append(problems, "environment.allowReset is not true, so run and reset refuse to start.")
		fixes = append(fixes, "Set environment.allowReset: true in the configuration of a test environment only.")
	}

	if token, denied := env.DeniedNameToken(); denied {
		problems = append(problems, fmt.Sprintf("environment.name %q holds the denied token %q.", env.Name, token))
		fixes = append(fixes, "Rename the environment, or pass --i-know-this-is-not-prod to run and reset if the name misleads.")
	} else {
		facts = append(facts, fmt.Sprintf("The name %q passes the denylist.", env.Name))
	}

	if fact, problem, fix := brokerMarkerResult(ctx, cfg); problem != "" {
		problems = append(problems, problem)
		fixes = append(fixes, fix)
	} else {
		facts = append(facts, fact)
	}

	if cfg.Targets.AppDB != nil && cfg.Targets.AppDB.DSN != "" {
		facts = append(facts, appDBMarkerFact(ctx, cfg.Targets.AppDB, env.Name))
	}

	facts = append(facts, "The reset touches: "+strings.Join(resetTargets(cfg), ", ")+".")

	message := strings.Join(append(problems, facts...), " ")
	if len(problems) > 0 {
		return CheckResult{Name: name, Status: statusFail, Message: message, Remediation: strings.Join(fixes, " ")}
	}
	return CheckResult{Name: name, Status: statusPass, Message: message}
}

// brokerMarkerResult reads the marker exchange in the vhost of amqpUrl. It
// returns a fact on success, or a problem with its fix.
func brokerMarkerResult(ctx context.Context, cfg *config.CitadelConfig) (fact, problem, fix string) {
	target := cfg.Targets.RabbitMQ
	vhost := target.VHost()
	marker := citadelamqp.EnvironmentMarkerName(cfg.Environment.NamePrefixOrDefault(), cfg.Environment.Name)
	path := vhostPath("exchanges", vhost) + "/" + url.PathEscape(marker)

	checkCtx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	req, err := managementRequest(checkCtx, target, path)
	if err != nil {
		return "", fmt.Sprintf("Cannot read the rabbitmq marker exchange %s: %s", marker, err), managementAccessRemediation
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Sprintf("Cannot read the rabbitmq marker exchange %s: %s", marker, RedactString(err.Error())), managementAccessRemediation
	}
	resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		return fmt.Sprintf("Found the rabbitmq marker exchange %s in vhost %s.", marker, vhost), "", ""
	case http.StatusNotFound:
		return "", fmt.Sprintf("The rabbitmq marker exchange %s is absent in vhost %s.", marker, vhost),
			fmt.Sprintf(`In a test environment only, declare it with PUT %s and the body {"type":"fanout","durable":true}.`, path)
	default:
		return "", fmt.Sprintf("Reading the rabbitmq marker exchange %s returned status %d.", marker, resp.StatusCode), managementAccessRemediation
	}
}

// appDBMarkerFact describes the app-db marker. Each outcome is a fact, and an
// absent marker carries the SQL that creates it.
func appDBMarkerFact(ctx context.Context, target *config.DatabaseTarget, environment string) string {
	create := fmt.Sprintf("CREATE TABLE %s (name varchar(255) PRIMARY KEY); INSERT INTO %s (name) VALUES ('%s');",
		db.EnvironmentMarkerTable, db.EnvironmentMarkerTable, strings.ReplaceAll(environment, "'", "''"))
	absent := func(reason string) string {
		return fmt.Sprintf("The app-db marker is %s, so a scenario with reset.truncate exits 2. In a test environment only, create it with: %s", reason, create)
	}

	handle, err := openDatabase(ctx, target)
	if err != nil {
		return absent("unreadable because the database does not answer: " + RedactString(err.Error()))
	}
	defer handle.Close()

	found, err := db.HasEnvironmentMarker(ctx, handle, targetDialect(target), environment)
	if err != nil {
		return absent(fmt.Sprintf("absent or unreadable: %s", RedactString(err.Error())))
	}
	if !found {
		return absent(fmt.Sprintf("absent: table %s holds no row with name %q", db.EnvironmentMarkerTable, environment))
	}
	return fmt.Sprintf("Found the app-db marker row %q in table %s.", environment, db.EnvironmentMarkerTable)
}

// resetTargets lists what the reset of SDD section 4.9 changes in each
// configured target.
func resetTargets(cfg *config.CitadelConfig) []string {
	var targets []string
	if cfg.Targets.WireMock != nil && cfg.Targets.WireMock.AdminURL != "" {
		targets = append(targets, "wiremock scenarios and request journal")
	}
	if cfg.Targets.RabbitMQ != nil && cfg.Targets.RabbitMQ.ManagementURL != "" {
		targets = append(targets, "rabbitmq queues of vhost "+cfg.Targets.RabbitMQ.VHost())
	}
	if cfg.Targets.EventCapture != nil && cfg.Targets.EventCapture.URL != "" {
		targets = append(targets, "event-capture buffer")
	}
	if cfg.Targets.EventTrigger != nil && cfg.Targets.EventTrigger.URL != "" {
		targets = append(targets, "event-trigger publish budget")
	}
	if cfg.Targets.AppDB != nil && cfg.Targets.AppDB.DSN != "" {
		targets = append(targets, "app-db tables of reset.truncate")
	}
	if len(targets) == 0 {
		targets = append(targets, "no configured target")
	}
	return targets
}
