package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/andersonten/simcitadel/internal/config"
	"github.com/andersonten/simcitadel/internal/contracts"
	"github.com/andersonten/simcitadel/internal/runner"
	"github.com/andersonten/simcitadel/internal/scenario"
)

// contractsPullOptions holds the flag values of citadel contracts pull.
type contractsPullOptions struct {
	global globalOptions
	only   stringList
}

// stringList is a flag that collects every value of a repeated flag.
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(v string) error {
	if v == "" {
		return errors.New("the value must not be empty")
	}
	*s = append(*s, v)
	return nil
}

// newContractsFlagSet returns the flag set of citadel contracts pull bound to o.
func newContractsFlagSet(o *contractsPullOptions) *flag.FlagSet {
	fs := newFlagSet("contracts pull", &o.global)
	fs.Var(&o.only, "only", "Pull only the named contracts entry; repeat the flag for more than one")
	return fs
}

func contractsCmd(args []string) int {
	if len(args) == 0 || args[0] != "pull" {
		fmt.Fprintln(os.Stderr, "Usage: citadel contracts pull [--config <path>] [--only <name>]...")
		return runner.ExitInvalidInput
	}
	var o contractsPullOptions
	rest, code := parseGlobals(newContractsFlagSet(&o), &o.global, args[1:])
	if code != runner.ExitSuccess {
		return code
	}
	if len(rest) > 0 {
		fmt.Fprintf(os.Stderr, "citadel contracts pull takes no positional argument: %s\n", strings.Join(rest, " "))
		return runner.ExitInvalidInput
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return executeContractsPull(ctx, &o)
}

// contractsPullEvent is one machine-readable result of citadel contracts pull.
type contractsPullEvent struct {
	Type         string `json:"type"`
	Name         string `json:"name,omitempty"`
	ContractType string `json:"contractType,omitempty"`
	Source       string `json:"source,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	Outcome      string `json:"outcome,omitempty"`
	Error        string `json:"error,omitempty"`
	ExitCode     *int   `json:"exitCode,omitempty"`
}

func executeContractsPull(ctx context.Context, o *contractsPullOptions) int {
	fail := func(code int, err error) int {
		if o.global.jsonOutput() {
			emitJSONLine(contractsPullEvent{Type: "contracts.pull.end", Outcome: "fail", Error: err.Error(), ExitCode: &code})
			return code
		}
		fmt.Fprintf(os.Stderr, "FAIL contracts pull: %v\n", err)
		return code
	}

	o.global.verbosef("load config %s\n", o.global.configPath)
	cfg, err := config.Load(o.global.configPath)
	if err != nil {
		return fail(runner.ExitInvalidInput, err)
	}
	if errs := scenario.ValidateConfigSecrets(cfg); len(errs) > 0 {
		return fail(runner.ExitInvalidInput, errors.Join(errs...))
	}

	records, err := contracts.Pull(ctx, cfg, o.only)
	if err != nil {
		return fail(contractsExitCode(err), err)
	}
	for _, r := range records {
		if o.global.jsonOutput() {
			emitJSONLine(contractsPullEvent{Type: "contracts.pull.result", Name: r.Name, ContractType: r.Type, Source: r.Source, SHA256: r.SHA256, Outcome: "pass"})
			continue
		}
		fmt.Printf("OK   %s %s %s\n", r.Name, r.Type, r.Source)
	}
	if o.global.jsonOutput() {
		code := runner.ExitSuccess
		emitJSONLine(contractsPullEvent{Type: "contracts.pull.end", Outcome: "pass", ExitCode: &code})
	}
	return runner.ExitSuccess
}

// contractsExitCode maps a contracts error to the exit code of SDD section 4.4.
func contractsExitCode(err error) int {
	var invalid *contracts.InvalidError
	var source *contracts.SourceError
	switch {
	case errors.As(err, &invalid):
		return runner.ExitInvalidInput
	case errors.As(err, &source):
		return runner.ExitEnvironment
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return runner.ExitEnvironment
	}
	return runner.ExitInternal
}

// validateContracts runs the contract checks for citadel validate and prints
// each finding and each coverage warning. It reports whether validate fails.
func (o *validateOptions) validateContracts(cfg *config.CitadelConfig, files []contracts.ScenarioFile) bool {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	o.global.verbosef("validate contracts\n")
	result, err := contracts.Validate(ctx, cfg, files)
	if err != nil {
		o.reportContract("fail", err.Error())
		return true
	}
	if result == nil {
		return false
	}
	for _, f := range result.Findings {
		o.reportContract("fail", f.String())
	}
	warnOutcome := "warn"
	if result.Strict {
		warnOutcome = "fail"
	}
	for _, w := range result.Warnings {
		o.reportContract(warnOutcome, w.String())
	}
	return result.Failed()
}

// reportContract prints one contract result in the format the output flag
// names.
func (o *validateOptions) reportContract(outcome, message string) {
	if o.global.jsonOutput() {
		emitJSONLine(validateEvent{Type: "validate.contract", Outcome: outcome, Errors: []string{message}})
		return
	}
	fmt.Fprintf(os.Stderr, "%-4s contract %s\n", strings.ToUpper(outcome), message)
}
