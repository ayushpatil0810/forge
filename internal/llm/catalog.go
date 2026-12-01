package llm

import (
	"math"
	"strings"
)

// ContextInfo encapsulates resolved context window details.
type ContextInfo struct {
	Window int    `json:"window"`
	Source string `json:"source"` // "override", "user_config", "server", "unknown"
	Known  bool   `json:"known"`
}

// PriceInfo encapsulates resolved model pricing (USD per million tokens).
type PriceInfo struct {
	InputPrice  float64 `json:"input_price"`
	OutputPrice float64 `json:"output_price"`
	Source      string  `json:"source"` // "user_config", "unknown"
	Known       bool    `json:"known"`
}

func (p PriceInfo) Cost(inputTokens, outputTokens int) float64 {
	return (float64(inputTokens)/1_000_000)*p.InputPrice + (float64(outputTokens)/1_000_000)*p.OutputPrice
}

// ResolveContextInfo resolves the context window using the strict precedence order:
// 1. Explicit override (--context-window flag or context.window config)
// 2. User-saved model context_window (user config)
// 3. Server-reported value
// 4. Unknown
func ResolveContextInfo(_, _ string, overrideWindow, userConfigWindow, serverWindow int) ContextInfo {
	if overrideWindow > 0 {
		return ContextInfo{Window: overrideWindow, Source: "override", Known: true}
	}
	if userConfigWindow > 0 {
		return ContextInfo{Window: userConfigWindow, Source: "user_config", Known: true}
	}
	if serverWindow > 0 {
		return ContextInfo{Window: serverWindow, Source: "server", Known: true}
	}
	return ContextInfo{Window: 0, Source: "unknown", Known: false}
}

// ResolvePriceInfo uses user prices and treats local and demo providers as free by default.
func ResolvePriceInfo(provider, _ string, input, output float64) PriceInfo {
	// shortcut: zero means unset in saved prices, use optional rates to represent explicit zero.
	if input > 0 && output > 0 && !math.IsInf(input, 0) && !math.IsInf(output, 0) {
		return PriceInfo{InputPrice: input, OutputPrice: output, Source: "user_config", Known: true}
	}
	if input == 0 && output == 0 {
		switch strings.ToLower(strings.TrimSpace(provider)) {
		case "ollama", "lmstudio", "mock":
			return PriceInfo{Source: "local", Known: true}
		}
	}
	return PriceInfo{Source: "unknown"}
}
