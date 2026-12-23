package otel_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/observability/otel"
)

var lookupTestCases = []struct {
	name       string
	model      string
	wantInput  float64
	wantOutput float64
}{
	// ── Anthropic ──────────────────────────────────────────
	{name: "claude-fable-5-2", model: "claude-fable-5-2", wantInput: 8.00, wantOutput: 40.00},
	{name: "claude-fable-5", model: "claude-fable-5", wantInput: 10.00, wantOutput: 50.00},
	{name: "claude-opus-5-5", model: "claude-opus-5-5", wantInput: 4.00, wantOutput: 20.00},
	{name: "claude-opus-5-6", model: "claude-opus-5-6", wantInput: 4.00, wantOutput: 20.00},
	{name: "claude-opus-5", model: "claude-opus-5", wantInput: 5.00, wantOutput: 25.00},
	{name: "claude-opus-4-8", model: "claude-opus-4-8", wantInput: 5.00, wantOutput: 25.00},
	{name: "claude-opus-4-7", model: "claude-opus-4-7", wantInput: 5.00, wantOutput: 25.00},
	{name: "claude-opus-4-6", model: "claude-opus-4-6", wantInput: 5.00, wantOutput: 25.00},
	{name: "claude-sonnet-5-5", model: "claude-sonnet-5-5", wantInput: 2.00, wantOutput: 10.00},
	{name: "claude-sonnet-5-6", model: "claude-sonnet-5-6", wantInput: 2.00, wantOutput: 10.00},
	{name: "claude-haiku-5-5", model: "claude-haiku-5-5", wantInput: 0.10, wantOutput: 0.50},
	{name: "claude-sonnet-5", model: "claude-sonnet-5", wantInput: 2.00, wantOutput: 10.00},
	{name: "claude-sonnet-4-5", model: "claude-sonnet-4-5", wantInput: 3.00, wantOutput: 15.00},
	{name: "claude-haiku-4-5", model: "claude-haiku-4-5", wantInput: 1.00, wantOutput: 5.00},

	// ── OpenAI GPT-5.5 ─────────────────────────────────────
	{name: "gpt-6-astra", model: "gpt-6-astra", wantInput: 10.00, wantOutput: 50.00},
	{name: "gpt-6-sol", model: "gpt-6-sol", wantInput: 2.00, wantOutput: 10.00},
	{name: "gpt-6.1-sol", model: "gpt-6.1-sol", wantInput: 2.00, wantOutput: 10.00},
	{name: "gpt-6.2-sol", model: "gpt-6.2-sol", wantInput: 2.00, wantOutput: 10.00},
	{name: "gpt-6.2-astra", model: "gpt-6.2-astra", wantInput: 8.00, wantOutput: 40.00},
	{name: "gpt-6.3-astra", model: "gpt-6.3-astra", wantInput: 8.00, wantOutput: 40.00},
	{name: "gpt-6.1-terra", model: "gpt-6.1-terra", wantInput: 1.00, wantOutput: 5.00},
	{name: "gpt-6-luna", model: "gpt-6-luna", wantInput: 0.10, wantOutput: 0.50},
	{name: "gpt-5.6-sol", model: "gpt-5.6-sol", wantInput: 4.00, wantOutput: 20.00},
	{name: "gpt-5.6-terra", model: "gpt-5.6-terra", wantInput: 2.00, wantOutput: 12.00},
	{name: "gpt-5.6-luna", model: "gpt-5.6-luna", wantInput: 0.20, wantOutput: 1.20},
	{name: "gpt-5.5", model: "gpt-5.5", wantInput: 5.00, wantOutput: 30.00},
	{name: "gpt-5.5-pro", model: "gpt-5.5-pro", wantInput: 30.00, wantOutput: 180.00},
	{name: "gpt-5.5-mini", model: "gpt-5.5-mini", wantInput: 0.50, wantOutput: 2.50},
	{name: "gpt-5.5-nano", model: "gpt-5.5-nano", wantInput: 0.15, wantOutput: 0.60},

	// ── xAI Grok ───────────────────────────────────────────
	{name: "grok-4.5", model: "grok-4.5", wantInput: 2.00, wantOutput: 6.00},
	{name: "grok-4.6", model: "grok-4.6", wantInput: 2.00, wantOutput: 6.00},
	{name: "grok-4.7", model: "grok-4.7", wantInput: 2.00, wantOutput: 6.00},
	{name: "muse-spark-1.3", model: "muse-spark-1.3", wantInput: 1.25, wantOutput: 4.25},
	{name: "muse-ember-1.0", model: "muse-ember-1.0", wantInput: 0.10, wantOutput: 0.50},
	{name: "muse-wonder-1.0", model: "muse-wonder-1.0", wantInput: 4.00, wantOutput: 20.00},

	// ── OpenAI GPT-5.4 ─────────────────────────────────────
	{name: "gpt-5.4", model: "gpt-5.4", wantInput: 2.50, wantOutput: 15.00},
	{name: "gpt-5.4-pro", model: "gpt-5.4-pro", wantInput: 30.00, wantOutput: 180.00},
	{name: "gpt-5.4-mini", model: "gpt-5.4-mini", wantInput: 0.75, wantOutput: 4.50},
	{name: "gpt-5.4-nano", model: "gpt-5.4-nano", wantInput: 0.20, wantOutput: 1.25},

	// ── OpenAI GPT-5 ───────────────────────────────────────
	{name: "gpt-5", model: "gpt-5", wantInput: 2.50, wantOutput: 10.00},
	{name: "gpt-5-chat", model: "gpt-5-chat", wantInput: 2.50, wantOutput: 10.00},
	{name: "gpt-5-mini", model: "gpt-5-mini", wantInput: 0.50, wantOutput: 2.00},
	{name: "gpt-5-nano", model: "gpt-5-nano", wantInput: 0.10, wantOutput: 0.40},

	// ── OpenAI GPT-4.x (legacy) ───────────────────────────
	{name: "gpt-4.1", model: "gpt-4.1", wantInput: 2.00, wantOutput: 8.00},
	{name: "gpt-4.1-mini", model: "gpt-4.1-mini", wantInput: 0.40, wantOutput: 1.60},
	{name: "gpt-4.1-nano", model: "gpt-4.1-nano", wantInput: 0.10, wantOutput: 0.40},
	{name: "gpt-4o", model: "gpt-4o", wantInput: 2.50, wantOutput: 10.00},
	{name: "gpt-4o-mini", model: "gpt-4o-mini", wantInput: 0.15, wantOutput: 0.60},

	// ── Google Gemini 3.x ──────────────────────────────────
	{name: "gemini-3-pro-preview", model: "gemini-3-pro-preview", wantInput: 2.00, wantOutput: 8.00},
	{name: "gemini-3.1-pro-preview", model: "gemini-3.1-pro-preview", wantInput: 2.00, wantOutput: 12.00},
	{name: "gemini-3-flash-preview", model: "gemini-3-flash-preview", wantInput: 0.50, wantOutput: 2.00},
	{name: "gemini-3.1-flash-lite-preview", model: "gemini-3.1-flash-lite-preview", wantInput: 0.10, wantOutput: 0.40},
	{name: "gemini-3.6-flash", model: "gemini-3.6-flash", wantInput: 1.50, wantOutput: 7.50},
	{name: "gemini-3.5-flash-lite", model: "gemini-3.5-flash-lite", wantInput: 0.30, wantOutput: 2.50},
	{name: "gemini-3.7-flash", model: "gemini-3.7-flash", wantInput: 1.50, wantOutput: 7.50},
	{name: "gemini-3.8-flash", model: "gemini-3.8-flash", wantInput: 1.50, wantOutput: 7.50},
	{name: "gemini-4-neon", model: "gemini-4-neon", wantInput: 3.00, wantOutput: 15.00},
	{name: "gemini-4-carbon", model: "gemini-4-carbon", wantInput: 4.00, wantOutput: 20.00},
	{name: "gemini-4-argon", model: "gemini-4-argon", wantInput: 4.00, wantOutput: 20.00},
	{name: "gemini-4-hydrogen", model: "gemini-4-hydrogen", wantInput: 1.50, wantOutput: 7.50},

	// ── Google Gemini 2.x (legacy) ─────────────────────────
	{name: "gemini-2.5-pro", model: "gemini-2.5-pro", wantInput: 1.25, wantOutput: 5.00},
	{name: "gemini-2.5-flash", model: "gemini-2.5-flash", wantInput: 0.30, wantOutput: 1.20},
	{name: "gemini-2.5-flash-lite", model: "gemini-2.5-flash-lite", wantInput: 0.10, wantOutput: 0.40},
	{name: "gemini-2.0-flash", model: "gemini-2.0-flash", wantInput: 0.10, wantOutput: 0.40},
	{name: "gemini-2.0-flash-lite", model: "gemini-2.0-flash-lite", wantInput: 0.075, wantOutput: 0.30},

	// ── Moonshot ───────────────────────────────────────────
	{name: "moonshotai/kimi-k3", model: "moonshotai/kimi-k3", wantInput: 3.00, wantOutput: 15.00},
	{name: "moonshotai/kimi-k3.1", model: "moonshotai/kimi-k3.1", wantInput: 2.00, wantOutput: 10.00},
	{name: "moonshotai/kimi-k2.7", model: "moonshotai/kimi-k2.7", wantInput: 0.95, wantOutput: 4.00},

	// ── MiniMax ────────────────────────────────────────────
	{name: "minimax/minimax-m3.1-flash", model: "minimax/minimax-m3.1-flash", wantInput: 0.15, wantOutput: 0.60},

	// ── Tencent ────────────────────────────────────────────
	{name: "tencent/hy4-flash", model: "tencent/hy4-flash", wantInput: 0.07, wantOutput: 0.28},

	// ── Open models (Concentrate) ──────────────────────────
	{name: "qwen/qwen3.8-flash", model: "qwen/qwen3.8-flash", wantInput: 0.113, wantOutput: 0.382},
	{name: "inclusionai/ling-3.2-flash", model: "inclusionai/ling-3.2-flash", wantInput: 0.30, wantOutput: 0.90},
	{name: "deepseek/deepseek-v4.1-flash-1017", model: "deepseek/deepseek-v4.1-flash-1017", wantInput: 0.30, wantOutput: 1.20},

	// ── Dated variants (8-digit suffix normalization) ──────
	{name: "claude-haiku-4-5-20251001", model: "claude-haiku-4-5-20251001", wantInput: 1.00, wantOutput: 5.00},
	{name: "claude-sonnet-4-5-20260315", model: "claude-sonnet-4-5-20260315", wantInput: 3.00, wantOutput: 15.00},
	{name: "claude-opus-4-7-20260101", model: "claude-opus-4-7-20260101", wantInput: 5.00, wantOutput: 25.00},
	{name: "claude-opus-4-8-20260528", model: "claude-opus-4-8-20260528", wantInput: 5.00, wantOutput: 25.00},
	{name: "gpt-5-12345678", model: "gpt-5-12345678", wantInput: 2.50, wantOutput: 10.00},
	{name: "gpt-4o-20250101", model: "gpt-4o-20250101", wantInput: 2.50, wantOutput: 10.00},
	{name: "gpt-4o-mini-20260601", model: "gpt-4o-mini-20260601", wantInput: 0.15, wantOutput: 0.60},
	{name: "gpt-4.1-mini-20251231", model: "gpt-4.1-mini-20251231", wantInput: 0.40, wantOutput: 1.60},
	{name: "gemini-2.5-pro-20260401", model: "gemini-2.5-pro-20260401", wantInput: 1.25, wantOutput: 5.00},
	{name: "gemini-2.5-flash-20260101", model: "gemini-2.5-flash-20260101", wantInput: 0.30, wantOutput: 1.20},

	// ── Unknown models ─────────────────────────────────────
	{name: "completely unknown", model: "nonexistent-model", wantInput: 0, wantOutput: 0},
	{name: "unknown with date suffix", model: "unknown-model-20251001", wantInput: 0, wantOutput: 0},
	{name: "Weave virtual model", model: "Weave", wantInput: 0, wantOutput: 0},
	{name: "empty string", model: "", wantInput: 0, wantOutput: 0},

	// ── Suffix edge cases (should NOT strip) ───────────────
	{name: "7-digit suffix not stripped", model: "claude-haiku-4-5-2025100", wantInput: 0, wantOutput: 0},
	{name: "9-digit suffix not stripped", model: "claude-haiku-4-5-202510011", wantInput: 0, wantOutput: 0},
	{name: "suffix with letters not stripped", model: "claude-haiku-4-5-2025abcd", wantInput: 0, wantOutput: 0},
}

func TestLookup(t *testing.T) {
	for _, tc := range lookupTestCases {
		t.Run(tc.name, func(t *testing.T) {
			got := otel.Lookup(tc.model)
			assert.InDelta(t, tc.wantInput, got.InputUSDPer1M, 1e-9)
			assert.InDelta(t, tc.wantOutput, got.OutputUSDPer1M, 1e-9)
		})
	}
}
