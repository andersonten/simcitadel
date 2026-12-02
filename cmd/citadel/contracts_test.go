package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andersonten/simcitadel/internal/contracts"
	"github.com/andersonten/simcitadel/internal/runner"
)

func TestContractsExitCode_ErrorKind_MapsToSection44(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"invalid input", fmt.Errorf("wrap: %w", &contracts.InvalidError{Msg: "bad"}), runner.ExitInvalidInput},
		{"source error", &contracts.SourceError{Msg: "down"}, runner.ExitEnvironment},
		{"cancelled", context.Canceled, runner.ExitEnvironment},
		{"other error", errors.New("disk full"), runner.ExitInternal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := contractsExitCode(tt.err); got != tt.want {
				t.Errorf("contractsExitCode(%v) = %d, want %d", tt.err, got, tt.want)
			}
		})
	}
}

func TestContractsCmd_NoPullVerb_IsInvalidInput(t *testing.T) {
	for _, args := range [][]string{nil, {"push"}, {"--config", "x.yaml"}} {
		if got := contractsCmd(args); got != runner.ExitInvalidInput {
			t.Errorf("contractsCmd(%v) = %d, want %d", args, got, runner.ExitInvalidInput)
		}
	}
}

func TestNewContractsFlagSet_RepeatedOnly_CollectsEveryName(t *testing.T) {
	var o contractsPullOptions
	fs := newContractsFlagSet(&o)
	fs.SetOutput(io.Discard)

	if err := fs.Parse([]string{"--only", "gateway", "--only", "events"}); err != nil {
		t.Fatalf("parse: %v", err)
	}

	if strings.Join(o.only, ",") != "gateway,events" {
		t.Errorf("only = %v, want [gateway events]", o.only)
	}
	if err := fs.Parse([]string{"--only", ""}); err == nil {
		t.Error("an empty --only value parses, want an error")
	}
}

func TestExecuteContractsPull_SourceAnswer_SelectsTheExitCode(t *testing.T) {
	definition, err := os.ReadFile(filepath.Join("..", "..", "internal", "contracts", "testdata", "journal-api.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		status int
		want   int
	}{
		{"entity found", http.StatusOK, runner.ExitSuccess},
		{"error status", http.StatusBadGateway, runner.ExitEnvironment},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.status != http.StatusOK {
					w.WriteHeader(tt.status)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"metadata": map[string]any{"etag": "e1"},
					"spec":     map[string]any{"type": "openapi", "definition": string(definition)},
				})
			}))
			t.Cleanup(srv.Close)
			t.Setenv("CITADEL_TEST_BACKSTAGE_TOKEN", "test-token")
			dir := t.TempDir()
			path := filepath.Join(dir, "citadel.yaml")
			body := "version: 1\nenvironment:\n  name: local\ncontracts:\n  backstage:\n    url: " + srv.URL +
				"\n    token: \"${CITADEL_TEST_BACKSTAGE_TOKEN}\"\n  apis:\n    - name: journal\n      backstage: journal\n"
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			o := contractsPullOptions{global: globalOptions{configPath: path, output: outputJSON}}

			got := executeContractsPull(context.Background(), &o)

			if got != tt.want {
				t.Fatalf("exit code = %d, want %d", got, tt.want)
			}
			_, statErr := os.Stat(filepath.Join(dir, "contracts", "journal.yaml"))
			if (statErr == nil) != (tt.want == runner.ExitSuccess) {
				t.Errorf("journal.yaml stat error = %v, want a file only on success", statErr)
			}
		})
	}
}
