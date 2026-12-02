package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/andersonten/simcitadel/internal/runner"
)

// guardConfig writes a configuration whose broker refuses every connection, so
// a command that passes the reset guard fails at exit 3 on the broker marker.
func guardConfig(t *testing.T, environment string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "citadel.yaml")
	body := "version: 1\nenvironment:\n" + environment + `targets:
  rabbitmq:
    amqpUrl: amqp://guest:guest@127.0.0.1:1/
    managementUrl: http://127.0.0.1:1
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

// TestResetCmd_ResetGuard_RefusesBeforeAnyTarget holds the reset guard of SDD
// section 4.9 on citadel reset. The opt-in and the denylist stop the command at
// exit 2 before it connects. The override flag lifts the denylist alone, so the
// command then reaches the broker and fails there at exit 3.
func TestResetCmd_ResetGuard_RefusesBeforeAnyTarget(t *testing.T) {
	cases := []struct {
		name        string
		environment string
		flags       []string
		want        int
	}{
		{
			name:        "no opt-in",
			environment: "  name: local\n",
			want:        runner.ExitInvalidInput,
		},
		{
			name:        "no opt-in with the override",
			environment: "  name: local\n",
			flags:       []string{"--" + runner.OverrideDenylistFlag},
			want:        runner.ExitInvalidInput,
		},
		{
			name:        "a denied name",
			environment: "  name: production\n  allowReset: true\n",
			want:        runner.ExitInvalidInput,
		},
		{
			name:        "a denied name with the override",
			environment: "  name: production\n  allowReset: true\n",
			flags:       []string{"--" + runner.OverrideDenylistFlag},
			want:        runner.ExitEnvironment,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"--config", guardConfig(t, tc.environment), "--output", "json"}, tc.flags...)
			var code int
			captureStdout(t, func() { code = resetCmd(args) })
			if code != tc.want {
				t.Errorf("resetCmd exit code = %d, want %d", code, tc.want)
			}
		})
	}
}

// TestSubcommands_RunAndReset_DefineTheOverrideFlag keeps the flag of SDD
// section 4.1 on the two commands that reset an environment.
func TestSubcommands_RunAndReset_DefineTheOverrideFlag(t *testing.T) {
	want := map[string]bool{"run": true, "reset": true}
	for _, sub := range subcommands() {
		t.Run(sub.name, func(t *testing.T) {
			defined := sub.newFlagSet().Lookup(runner.OverrideDenylistFlag) != nil
			if defined != want[sub.name] {
				t.Errorf("subcommand %s defines --%s = %v, want %v", sub.name, runner.OverrideDenylistFlag, defined, want[sub.name])
			}
		})
	}
}
