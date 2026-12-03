package diagnostics

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/andersonten/simcitadel/internal/bearer"
	"github.com/andersonten/simcitadel/internal/config"
)

// tokenProbe is one sidecar of the token check. The probe request has no side
// effect: the trigger answers 400 to an empty publish, and the capture count
// only reads.
type tokenProbe struct {
	name   string
	envVar string
	key    string
	method string
	path   string
	body   string
	url    string
	token  string
}

// checkSidecarTokens covers the token row of SDD section 12.3. It fails when a
// bearer token of SDD section 3.3 is set on one side only, or when the two
// values differ. A run in each of these states fails with a 401 or sends a
// credential that the service ignores.
func checkSidecarTokens(ctx context.Context, cfg *config.CitadelConfig) []CheckResult {
	if cfg == nil {
		return nil
	}
	var probes []tokenProbe
	if t := cfg.Targets.EventTrigger; t != nil && t.URL != "" {
		probes = append(probes, tokenProbe{
			name: "event-trigger-token", envVar: "EVENT_TRIGGER_TOKEN", key: "targets.event-trigger.token",
			method: http.MethodPost, path: "/publish", body: "{}", url: t.URL, token: t.Token,
		})
	}
	if t := cfg.Targets.EventCapture; t != nil && t.URL != "" {
		probes = append(probes, tokenProbe{
			name: "event-capture-token", envVar: "EVENT_CAPTURE_TOKEN", key: "targets.event-capture.token",
			method: http.MethodGet, path: "/captured/count?runId=citadel-doctor", url: t.URL, token: t.Token,
		})
	}

	results := make([]CheckResult, 0, len(probes))
	for _, p := range probes {
		results = append(results, p.check(ctx))
	}
	return results
}

func (p tokenProbe) check(ctx context.Context) CheckResult {
	open, err := p.send(ctx, "")
	if err != nil {
		return CheckResult{Name: p.name, Status: statusSkip,
			Message: fmt.Sprintf("Cannot reach %s, so the token check cannot run: %s", p.url, err)}
	}

	if p.token == "" {
		if open == http.StatusUnauthorized {
			return CheckResult{Name: p.name, Status: statusFail,
				Message:     fmt.Sprintf("The service at %s requires a bearer token, and the configuration sets none.", p.url),
				Remediation: fmt.Sprintf("Set %s to a ${VAR} reference that holds the %s value of the service.", p.key, p.envVar)}
		}
		return CheckResult{Name: p.name, Status: statusPass,
			Message: "The service requires no token, and the configuration sets no token."}
	}

	if open != http.StatusUnauthorized {
		return CheckResult{Name: p.name, Status: statusFail,
			Message:     fmt.Sprintf("The configuration sets %s, but the service at %s has no token and accepts a request without one.", p.key, p.url),
			Remediation: fmt.Sprintf("Set %s on the service to the same value, or remove %s from the configuration.", p.envVar, p.key)}
	}

	authorized, err := p.send(ctx, p.token)
	if err != nil {
		return CheckResult{Name: p.name, Status: statusSkip,
			Message: fmt.Sprintf("Cannot reach %s, so the token check cannot run: %s", p.url, err)}
	}
	if authorized == http.StatusUnauthorized {
		return CheckResult{Name: p.name, Status: statusFail,
			Message:     fmt.Sprintf("The service at %s rejects the token of %s.", p.url, p.key),
			Remediation: fmt.Sprintf("Make %s equal to %s of the service. In Kubernetes, read the value from the chart Secret.", p.key, p.envVar)}
	}
	return CheckResult{Name: p.name, Status: statusPass,
		Message: "The service requires a bearer token and accepts the configured token."}
}

// send makes the probe request and returns the status code.
func (p tokenProbe) send(ctx context.Context, token string) (int, error) {
	checkCtx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	var body io.Reader
	if p.body != "" {
		body = strings.NewReader(p.body)
	}
	req, err := http.NewRequestWithContext(checkCtx, p.method, strings.TrimRight(p.url, "/")+p.path, body)
	if err != nil {
		return 0, fmt.Errorf("build the token probe: %w", err)
	}
	if p.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	bearer.Set(req, token)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("send the token probe: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}
