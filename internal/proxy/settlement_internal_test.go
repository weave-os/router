package proxy

import (
	"context"
	"testing"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/telemetry"
)

func settlementRowTestFacts(extractor *telemetry.UsageExtractor, start time.Time) settlementRowFacts {
	return settlementRowFacts{
		installationID: "inst-1", requestID: "req-1", requestStart: start,
		requestedModel: "m1", decision: router.Decision{Provider: "anthropic", Model: "m1", Reason: "test"},
		decisionProvider: "anthropic", stickyHit: true, pinTier: "pin", pinAgeSec: 5,
		embedInput: "embed", estimatedInputTokens: 42,
		usage:             settlementTurnUsage{in: 10, out: 3, cacheCreation: 2, cacheRead: 4, requestedInputCost: 0.25},
		reqPricing:        catalog.Pricing{},
		actPricing:        catalog.Pricing{},
		routeMs:           7,
		upstreamLatencyMs: 11,
		obs: observationContext{
			CaptureMode:             "full",
			ClassifierArtifactID:    "cls-1",
			SelectionHeadGeneration: 7,
			CandidateModels:         []string{"m1"},
		},
		extractor:  extractor,
		sessionKey: []byte{1, 2, 3},
		turnType:   "main_loop",
	}
}

func TestSettlementTelemetryRowSurfaceDivergences(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	s := &Service{clock: func() time.Time { return start.Add(time.Minute) }}
	extractor := telemetry.NewUsageExtractor(providers.ProviderAnthropic)
	extractor.Consume([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"speed\":\"fast\",\"inference_geo\":\"us\"}}}\n\n"))
	if extractor.Speed() != catalog.SpeedFast {
		t.Fatalf("test fixture speed = %q, want %q", extractor.Speed(), catalog.SpeedFast)
	}
	if extractor.InferenceGeo() != catalog.InferenceGeoUS {
		t.Fatalf("test fixture inference geo = %q, want %q", extractor.InferenceGeo(), catalog.InferenceGeoUS)
	}

	messagesFacts := settlementRowTestFacts(extractor, start)
	messagesFacts.includeCache1h = true
	messagesFacts.includeSpeedGeo = true
	messagesFacts.includeLimitHeaders = true
	messagesFacts.includeFinishReasons = true
	messagesFacts.includeToolBlocks = true
	messagesFacts.includeClassifier = true
	messagesFacts.captureMode = "full"
	messagesFacts.failoverUsed = boolPtrTrue(false)
	messagesFacts.failoverAttempted = boolPtrTrue(true)
	messagesRow := settlementTelemetryRow(ctx, s, messagesFacts)
	if messagesRow.DecisionProvider != "anthropic" {
		t.Fatalf("messages DecisionProvider = %q, want anthropic", messagesRow.DecisionProvider)
	}
	if messagesRow.FailoverUsed == nil || *messagesRow.FailoverUsed {
		t.Fatalf("messages FailoverUsed = %v, want non-nil false", messagesRow.FailoverUsed)
	}
	if messagesRow.ClassifierArtifactID != "cls-1" || messagesRow.SelectionHeadGeneration == nil || *messagesRow.SelectionHeadGeneration != 7 {
		t.Fatalf("messages classifier/selection fields not copied: %+v", messagesRow)
	}
	if messagesRow.Speed != string(catalog.SpeedFast) {
		t.Fatalf("messages Speed = %q, want %q", messagesRow.Speed, catalog.SpeedFast)
	}
	if messagesRow.InferenceGeo != string(catalog.InferenceGeoUS) {
		t.Fatalf("messages InferenceGeo = %q, want %q", messagesRow.InferenceGeo, catalog.InferenceGeoUS)
	}
	if messagesRow.TotalLatencyMs != 60000 {
		t.Fatalf("messages TotalLatencyMs = %d, want 60000", messagesRow.TotalLatencyMs)
	}

	geminiFacts := settlementRowTestFacts(extractor, start)
	geminiFacts.decisionProvider = "finalprov"
	geminiFacts.captureMode = "full"
	geminiFacts.failoverUsed = boolPtrTrue(true)
	geminiRow := settlementTelemetryRow(ctx, s, geminiFacts)
	if geminiRow.DecisionProvider != "finalprov" {
		t.Fatalf("gemini DecisionProvider = %q, want finalprov", geminiRow.DecisionProvider)
	}
	if geminiRow.ClassifierArtifactID != "" || geminiRow.SelectionHeadGeneration != nil {
		t.Fatalf("gemini classifier/selection fields leaked: %q %v", geminiRow.ClassifierArtifactID, geminiRow.SelectionHeadGeneration)
	}
	if geminiRow.Speed != "" || geminiRow.InferenceGeo != "" || geminiRow.CacheCreation1hTokens != nil {
		t.Fatalf("gemini speed/geo/cache1h leaked: %q %q %v", geminiRow.Speed, geminiRow.InferenceGeo, geminiRow.CacheCreation1hTokens)
	}
	if geminiRow.FailoverUsed == nil || !*geminiRow.FailoverUsed {
		t.Fatalf("gemini FailoverUsed = %v, want non-nil true", geminiRow.FailoverUsed)
	}
	if geminiRow.CaptureMode != "full" {
		t.Fatalf("gemini CaptureMode = %q, want full", geminiRow.CaptureMode)
	}

	bypassFacts := settlementRowTestFacts(extractor, start)
	bypassFacts.includeClassifier = true
	bypassFacts.captureMode = "full"
	bypassRow := settlementTelemetryRow(ctx, s, bypassFacts)
	if bypassRow.FailoverUsed != nil {
		t.Fatalf("bypass FailoverUsed = %v, want nil", *bypassRow.FailoverUsed)
	}
	if bypassRow.RequestedInputCostUSD != 0.25 {
		t.Fatalf("bypass RequestedInputCostUSD = %v, want 0.25", bypassRow.RequestedInputCostUSD)
	}
}
