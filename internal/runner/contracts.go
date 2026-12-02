package runner

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/andersonten/simcitadel/internal/config"
	"github.com/andersonten/simcitadel/internal/contracts"
)

// checkContracts runs the contract checks of phase 2. A finding, a coverage
// warning in strict mode, or an unusable contract set is an InvalidInputError.
// Each coverage warning is logged.
func checkContracts(ctx context.Context, cfg *config.CitadelConfig, files []contracts.ScenarioFile) error {
	result, err := contracts.Validate(ctx, cfg, files)
	if err != nil {
		var invalid *contracts.InvalidError
		if errors.As(err, &invalid) {
			return &InvalidInputError{Msg: invalid.Msg}
		}
		return err
	}
	if result == nil {
		return nil
	}
	for _, w := range result.Warnings {
		slog.Warn("contract coverage warning", "file", w.File, "path", w.Path, "message", w.Message, "strict", result.Strict)
	}
	if !result.Failed() {
		return nil
	}
	var problems []string
	for _, f := range result.Findings {
		problems = append(problems, "contract "+f.String())
	}
	if result.Strict {
		for _, w := range result.Warnings {
			problems = append(problems, "contract "+w.String())
		}
	}
	return &InvalidInputError{Msg: strings.Join(problems, "\n")}
}
