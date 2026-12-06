// Package runtimecfg defines the worker's initial configuration and model policy without wiring either into fleet-control.
package runtimecfg

import "errors"

// Model and budget defaults are fixed by ADR-0002.
const (
	DefaultModel              = "Gemini 4 Neon"
	DefaultMonthlyCapUSDCents = 5_000
)

// Config contains the worker's transport choices. The zero value is invalid.
type Config struct {
	ToolPath   string
	JobChannel string
}

// Parse rejects unset and reserved settings so a worker cannot fall back to another transport.
func Parse(toolPath, jobChannel string) (Config, error) {
	if toolPath != "ingress" {
		return Config{}, errors.New("TOOL_PATH must be ingress")
	}
	if jobChannel != "http" {
		return Config{}, errors.New("JOB_CHANNEL must be http")
	}
	return Config{ToolPath: toolPath, JobChannel: jobChannel}, nil
}

// ModelAllowed checks ADR model names. Provider-specific IDs and team approval are separate.
func ModelAllowed(model string, viaCopilotAPI bool) bool {
	switch model {
	case DefaultModel:
		return true
	case "GPT-6.x Sol", "GPT-6.x Astra":
		return viaCopilotAPI
	default:
		// Gemini 4 Carbon waits for Vertex price and EU availability check (owner decision 2026-12-06, navikt/copilot#3369).
		return false
	}
}

// WithinDefaultMonthlyCap checks a proposed team total; it does not reserve funds.
func WithinDefaultMonthlyCap(totalUSDCents uint64) bool {
	return totalUSDCents <= DefaultMonthlyCapUSDCents
}
