package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestEnvironmentConfig_DeniedNameToken_MatchesWholeTokens holds the denylist
// of SDD section 4.9. The check splits the name on "-", "_" and "." and
// compares each token without regard to case, so a token that only contains a
// denied word does not match.
func TestEnvironmentConfig_DeniedNameToken_MatchesWholeTokens(t *testing.T) {
	cases := []struct {
		name      string
		envName   string
		wantToken string
	}{
		{"a test name", "local", ""},
		{"an empty name", "", ""},
		{"the bare word prod", "prod", "prod"},
		{"an upper case word", "PROD", "prod"},
		{"a token after a dash", "team-prod", "prod"},
		{"a mixed case token after an underscore", "team_Production", "production"},
		{"a token between dots", "eu.live.1", "live"},
		{"a denied word inside a token", "product-review", ""},
		{"a denied prefix of a token", "liveness", ""},
		{"a token after a separator at the start", "-prod", "prod"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, denied := EnvironmentConfig{Name: tc.envName}.DeniedNameToken()
			if got != tc.wantToken || denied != (tc.wantToken != "") {
				t.Errorf("DeniedNameToken(%q) = (%q, %v), want (%q, %v)",
					tc.envName, got, denied, tc.wantToken, tc.wantToken != "")
			}
		})
	}
}

// TestLoad_AllowReset_IsReadFromTheEnvironmentBlock holds the opt-in key of
// SDD section 5.1. A file without the key leaves the reset refused.
func TestLoad_AllowReset_IsReadFromTheEnvironmentBlock(t *testing.T) {
	cases := []struct {
		name  string
		block string
		want  bool
	}{
		{"the key set to true", "  allowReset: true\n", true},
		{"the key set to false", "  allowReset: false\n", false},
		{"no key", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "citadel.yaml")
			body := "version: 1\nenvironment:\n  name: local\n" + tc.block
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.Environment.AllowReset != tc.want {
				t.Errorf("AllowReset = %v, want %v", cfg.Environment.AllowReset, tc.want)
			}
		})
	}
}
