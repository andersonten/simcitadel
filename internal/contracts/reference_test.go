package contracts

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/andersonten/simcitadel/internal/config"
	"github.com/andersonten/simcitadel/internal/scenario"
)

// referenceTargets supplies an address for every target of the reference
// config. The contract source variables stay unset, because validate must not
// need them.
var referenceTargets = map[string]string{
	"WIREMOCK_URL":            "http://wiremock.test:8080",
	"WIREMOCK_ADMIN_URL":      "http://wiremock.test:8080/__admin",
	"EVENT_TRIGGER_URL":       "http://event-trigger.test:8080",
	"EVENT_CAPTURE_URL":       "http://event-capture.test:8080",
	"RABBITMQ_AMQP_URL":       "amqp://user:pass@rabbitmq.test:5672/",
	"RABBITMQ_MANAGEMENT_URL": "http://rabbitmq.test:15672",
	"APP_URL":                 "http://app.test:8080",
	"APP_DB_DSN":              "postgres://user:pass@db.test:5432/app",
}

func TestValidate_ReferencePack_HasNoFindingAndNoWarning(t *testing.T) {
	for name, value := range referenceTargets {
		t.Setenv(name, value)
	}
	dir := filepath.Join("..", "..", "examples", "reference")
	cfg, err := config.Load(filepath.Join(dir, "citadel.yaml"))
	if err != nil {
		t.Fatalf("load the reference config: %v", err)
	}
	paths, err := scenario.ExpandPaths([]string{filepath.Join(dir, "scenarios")})
	if err != nil {
		t.Fatal(err)
	}
	var files []ScenarioFile
	for _, path := range paths {
		sc, err := scenario.Parse(path)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		files = append(files, ScenarioFile{Path: path, Scenario: sc})
	}
	if len(files) == 0 {
		t.Fatal("the reference pack has no scenario")
	}

	result, err := Validate(context.Background(), cfg, files)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}

	if result == nil {
		t.Fatal("Validate returned no result for a config with a contracts block")
	}
	if f, w := findingStrings(result), warningStrings(result); len(f) != 0 || len(w) != 0 {
		t.Errorf("findings = %q, warnings = %q, want none", f, w)
	}
}
