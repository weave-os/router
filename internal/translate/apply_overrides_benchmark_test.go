package translate

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tidwall/gjson"
)

func benchmarkLargeAnthropicBody() []byte {
	var b strings.Builder
	b.WriteString(`{"model":"claude-sonnet-4-5","max_tokens":8192,"stream":true,"tools":[`)
	for i := 0; i < 40; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"name":"tool_%d","description":"Tool %d.","input_schema":{"type":"object","properties":{"path":{"type":"string"}}},"input":{"path":"main.go"}}`, i, i)
	}
	b.WriteString(`],"messages":[`)
	b.WriteString(`{"role":"user","content":[{"type":"text","text":"Read main.go first."}]}`)
	b.WriteString(`,{"role":"assistant","content":[{"type":"tool_use","id":"toolu_bench_1","name":"tool_0","input":{"path":"main.go"}}]}`)
	b.WriteString(`,{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_bench_1","content":"`)
	for i := 0; i < 12000; i++ {
		b.WriteString("line of source output for the benchmark\\n")
	}
	b.WriteString(`"}]}`)
	b.WriteString(`,{"role":"assistant","content":[{"type":"text","text":"done"}]}]}`)
	return []byte(b.String())
}

func benchmarkLargeOpenAIBody() []byte {
	var b strings.Builder
	b.WriteString(`{"model":"gpt-4o","max_tokens":8192,"messages":[`)
	b.WriteString(`{"role":"user","content":"Read main.go first."}`)
	b.WriteString(`,{"role":"user","content":"`)
	for i := 0; i < 12000; i++ {
		b.WriteString("line of source output for the benchmark\\n")
	}
	b.WriteString(`"}]}`)
	return []byte(b.String())
}

func reportPercentiles(b *testing.B, samples []int64) {
	b.Helper()
	b.StopTimer()
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	b.ReportMetric(float64(nearestRank(samples, 0.50)), "p50-ns/op")
	b.ReportMetric(float64(nearestRank(samples, 0.95)), "p95-ns/op")
	b.ReportMetric(float64(nearestRank(samples, 0.99)), "p99-ns/op")
	b.ReportMetric(float64(nearestRank(samples, 1.00)), "p100-ns/op")
}

func nearestRank(sorted []int64, percentile float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(percentile*float64(len(sorted))) - 1
	if rank < 0 {
		rank = 0
	}
	if rank >= len(sorted) {
		rank = len(sorted) - 1
	}
	return sorted[rank]
}

func BenchmarkApplyOverridesFusedVsSequential(b *testing.B) {
	body := benchmarkLargeAnthropicBody()
	ov := EmitOverrides{
		Model:                            "claude-sonnet-4-5",
		StripUnsignedThinkingBlocks:      true,
		StripForeignSignedThinkingBlocks: true,
		StripThoughtSignature:            true,
		SanitizeToolUseIDs:               true,
		SanitizeAnthropicToolSchemas:     true,
		ForceOutputConfigEffort:          "high",
		DefaultMaxTokensKey:              "max_tokens",
		DefaultMaxTokensValue:            4096,
	}
	b.Run("fused", func(b *testing.B) {
		b.SetBytes(int64(len(body)))
		samples := make([]int64, b.N)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			start := time.Now()
			if _, err := applyOverrides(body, ov); err != nil {
				b.Fatal(err)
			}
			samples[i] = time.Since(start).Nanoseconds()
		}
		reportPercentiles(b, samples)
	})
	b.Run("sequential", func(b *testing.B) {
		b.SetBytes(int64(len(body)))
		samples := make([]int64, b.N)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			start := time.Now()
			if _, err := refApplyOverrides(body, ov); err != nil {
				b.Fatal(err)
			}
			samples[i] = time.Since(start).Nanoseconds()
		}
		reportPercentiles(b, samples)
	})
}

func BenchmarkValidateJSONObject500KB(b *testing.B) {
	body := benchmarkLargeOpenAIBody()
	b.ReportAllocs()
	b.Run("fast", func(b *testing.B) {
		b.SetBytes(int64(len(body)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := validateJSONObject(body); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("parse", func(b *testing.B) {
		b.SetBytes(int64(len(body)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
				b.Fatal("expected valid object")
			}
		}
	})
}

func BenchmarkEnvelopeStats500KB(b *testing.B) {
	body := benchmarkLargeAnthropicBody()
	env, err := ParseAnthropic(body)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("warm", func(b *testing.B) {
		b.SetBytes(int64(len(body)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = env.FullTokenEstimate()
			_ = env.ContextOverflowTokenEstimate()
			_ = env.ImageCount()
			_ = env.HasImages()
			_ = env.SignatureTokenSavings()
		}
	})
	b.Run("cold_turn", func(b *testing.B) {
		b.SetBytes(int64(len(body)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			env.stats.Store(nil)
			_ = env.FullTokenEstimate()
			_ = env.ContextOverflowTokenEstimate()
			_ = env.ImageCount()
			_ = env.HasImages()
			_ = env.SignatureTokenSavings()
		}
	})
}
