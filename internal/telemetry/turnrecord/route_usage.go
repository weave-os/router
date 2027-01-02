package turnrecord

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/armid"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/sessionpin"
)

const EffortSourceGatewayReport = "gateway_report"

type RouteUsageTelemetry struct {
	OptedInModels             []string `json:"opted_in_models,omitempty"`
	RequestID                 string   `json:"req,omitempty"`
	RequestedModel            string   `json:"req_model,omitempty"`
	BaselineModel             string   `json:"base_model,omitempty"`
	DecisionReason            string   `json:"reason,omitempty"`
	APIKeyID                  string   `json:"key,omitempty"`
	RouterUserID              string   `json:"user,omitempty"`
	ClientSessionID           string   `json:"session,omitempty"`
	DeviceID                  string   `json:"device,omitempty"`
	ClientApp                 string   `json:"app,omitempty"`
	TurnType                  string   `json:"turn,omitempty"`
	StickyHit                 bool     `json:"sticky,omitempty"`
	PinTier                   string   `json:"pin_tier,omitempty"`
	PinAgeSec                 int64    `json:"pin_age,omitempty"`
	EstimatedInputTokens      int      `json:"est_in,omitempty"`
	RouteLatencyMs            int64    `json:"route_ms,omitempty"`
	FreshDecisionModel        string   `json:"fresh,omitempty"`
	RouteID                   string   `json:"route_id,omitempty"`
	EffortSelected            string   `json:"eff_sel,omitempty"`
	EffortSent                string   `json:"eff_sent,omitempty"`
	EffortSource              string   `json:"eff_src,omitempty"`
	CompactEffort             string   `json:"compact_effort,omitempty"`
	PlannerOutcome            string   `json:"pl_out,omitempty"`
	PlannerReason             string   `json:"pl_reason,omitempty"`
	PlannerPinModel           string   `json:"pl_pin,omitempty"`
	PlannerPinProvider        string   `json:"pl_prov,omitempty"`
	PlannerExpectedSavingsUSD *float64 `json:"pes,omitempty"`
	PlannerEvictionCostUSD    *float64 `json:"pec,omitempty"`
	PlannerPinCacheCold       *bool    `json:"ppc,omitempty"`
	PolicyPinRequested        *bool    `json:"pp_req,omitempty"`
	PolicyPinHonoured         *bool    `json:"pp_hon,omitempty"`
	PriorPromptTokens         int      `json:"ppt,omitempty"`
	PriorServedEndedAtMicros  int64    `json:"psea,omitempty"`
	PrefixTrimmed             bool     `json:"ptrim,omitempty"`
}

func MarshalRouteUsageTelemetry(t RouteUsageTelemetry) (json.RawMessage, error) {
	raw, err := json.Marshal(t)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

type RouteUsageParamsInput struct {
	InstallationID   uuid.UUID
	SessionKey       []byte
	PinRole          string
	Strategy         string
	ServedProvider   string
	OriginalBinding  bool
	PriorServedModel string
	DecidedAt        time.Time
	Now              time.Time
	FallbackAPIKeyID string
	FallbackUserID   string
	TelemetryPayload json.RawMessage
	Usage            sessionpin.Usage
	Report           router.RouteUsageReport
}

func supportsGatewayEffort(model, effort string) bool {
	spec := router.Lookup(model)
	switch effort {
	case "none":
		return spec.Supports(router.CapNoneEffort)
	case "minimal":
		return spec.Supports(router.CapMinimalEffort)
	default:
		return slices.Contains(spec.Reasoning().Levels, effort)
	}
}

type RouteUsageSpanFields struct {
	WarmPrefill       int
	RecommendedEffort string
}

func BuildRouteUsageParams(in RouteUsageParamsInput) (InsertTelemetryParams, RouteUsageSpanFields, bool) {
	var spanFields RouteUsageSpanFields
	if in.InstallationID == uuid.Nil {
		return InsertTelemetryParams{}, spanFields, false
	}
	var tel RouteUsageTelemetry
	if len(in.TelemetryPayload) > 0 {
		if err := json.Unmarshal(in.TelemetryPayload, &tel); err != nil {
			return InsertTelemetryParams{}, spanFields, false
		}
	}
	requestID := tel.RequestID
	if requestID == "" {
		return InsertTelemetryParams{}, spanFields, false
	}
	servedModel, _ := armid.SplitEffort(in.Usage.ServedModel)
	if effort := in.Report.AppliedEffort; effort != "" || in.Report.AppliedEffortPresent {
		if supportsGatewayEffort(servedModel, effort) {
			tel.EffortSent = effort
			tel.EffortSource = EffortSourceGatewayReport
		}
	} else if in.OriginalBinding && tel.CompactEffort != "" && supportsGatewayEffort(servedModel, tel.CompactEffort) {
		spanFields.RecommendedEffort = tel.CompactEffort
	}
	baselineModel := cmp.Or(tel.BaselineModel, tel.RequestedModel)
	reqPricing, _ := catalog.PrimaryPriceFor(baselineModel)
	actPricing, ok := catalog.PriceFor(in.ServedProvider, servedModel)
	if !ok {
		actPricing, _ = catalog.PrimaryPriceFor(servedModel)
		actPricing = actPricing.WithoutInferenceGeoPremium()
	}
	usageModifiers := catalog.UsageModifiers{
		CacheCreation1h: in.Report.CacheCreation1hInputTokens,
		InferenceGeo:    catalog.InferenceGeo(in.Report.InferenceGeo),
	}
	promptTokens := catalog.PromptTokens(in.Usage.InputTokens, in.Usage.CachedWriteTokens, in.Usage.CachedReadTokens, in.ServedProvider)
	warmPrefill := routeUsageWarmPrefill(in, tel, servedModel, baselineModel)
	spanFields.WarmPrefill = warmPrefill
	totalLatencyMs := max(in.Now.Sub(in.DecidedAt).Milliseconds(), tel.RouteLatencyMs)
	return InsertTelemetryParams{
		InstallationID:            in.InstallationID.String(),
		APIKeyID:                  cmp.Or(tel.APIKeyID, in.FallbackAPIKeyID),
		RequestID:                 requestID,
		SpanType:                  "router.upstream",
		TraceID:                   requestID,
		Timestamp:                 in.DecidedAt,
		RequestedModel:            tel.RequestedModel,
		DecisionModel:             servedModel,
		DecisionProvider:          in.ServedProvider,
		DecisionReason:            tel.DecisionReason,
		EstimatedInputTokens:      int32(tel.EstimatedInputTokens),
		StickyHit:                 tel.StickyHit,
		PinTier:                   tel.PinTier,
		PinAgeSec:                 int64PtrIf(tel.StickyHit && tel.PinAgeSec > 0, tel.PinAgeSec),
		InputTokens:               int32(in.Usage.InputTokens),
		OutputTokens:              int32(in.Usage.OutputTokens),
		CacheCreationTokens:       int32PtrIfPositive(in.Usage.CachedWriteTokens),
		CacheCreation1hTokens:     cacheCreation1hPtr(in.Usage.CachedWriteTokens, usageModifiers.CacheCreation1h),
		CacheReadTokens:           int32PtrIfPositive(in.Usage.CachedReadTokens),
		InferenceGeo:              string(usageModifiers.InferenceGeo),
		RequestedInputCostUSD:     catalog.CounterfactualInputCost(in.Usage.InputTokens, in.Usage.CachedWriteTokens, in.Usage.CachedReadTokens, warmPrefill, reqPricing, in.ServedProvider, usageModifiers),
		RequestedOutputCostUSD:    catalog.EffectiveOutputCost(promptTokens, in.Usage.OutputTokens, reqPricing, usageModifiers),
		ActualInputCostUSD:        catalog.EffectiveInputCost(in.Usage.InputTokens, in.Usage.CachedWriteTokens, in.Usage.CachedReadTokens, actPricing, in.ServedProvider, usageModifiers),
		ActualOutputCostUSD:       catalog.EffectiveOutputCost(promptTokens, in.Usage.OutputTokens, actPricing, usageModifiers),
		RouteLatencyMs:            tel.RouteLatencyMs,
		TotalLatencyMs:            totalLatencyMs,
		UpstreamStatusCode:        http.StatusOK,
		Strategy:                  in.Strategy,
		RouteID:                   tel.RouteID,
		DeviceID:                  tel.DeviceID,
		SessionID:                 tel.ClientSessionID,
		RouterUserID:              cmp.Or(tel.RouterUserID, in.FallbackUserID),
		ClientApp:                 tel.ClientApp,
		TurnType:                  tel.TurnType,
		StopReason:                nonEmptyStringPtr(in.Report.StopReason),
		SessionKey:                in.SessionKey,
		Role:                      in.PinRole,
		FreshDecisionModel:        tel.FreshDecisionModel,
		EffortSelected:            tel.EffortSelected,
		EffortSent:                tel.EffortSent,
		EffortSource:              tel.EffortSource,
		PlannerOutcome:            tel.PlannerOutcome,
		PlannerReason:             tel.PlannerReason,
		PlannerPinModel:           tel.PlannerPinModel,
		PlannerPinProvider:        tel.PlannerPinProvider,
		PlannerExpectedSavingsUSD: tel.PlannerExpectedSavingsUSD,
		PlannerEvictionCostUSD:    tel.PlannerEvictionCostUSD,
		PlannerPinCacheCold:       tel.PlannerPinCacheCold,
		PolicyPinRequested:        tel.PolicyPinRequested,
		PolicyPinHonoured:         tel.PolicyPinHonoured,
	}, spanFields, true
}

func routeUsageWarmPrefill(in RouteUsageParamsInput, tel RouteUsageTelemetry, servedModel, baselineModel string) int {
	if in.Usage.CachedWriteTokens <= 0 || in.PriorServedModel == "" || tel.PrefixTrimmed || tel.PriorServedEndedAtMicros <= 0 {
		return 0
	}
	if candidates.BaseModelOf(in.PriorServedModel) == servedModel {
		return 0
	}
	baseline, ok := catalog.ByID(baselineModel)
	if !ok {
		return 0
	}
	if in.DecidedAt.Sub(time.UnixMicro(tel.PriorServedEndedAtMicros)) >= catalog.PromptCacheTTLFor(baseline.ID, baseline.PrimaryProvider()) {
		return 0
	}
	return min(in.Usage.CachedWriteTokens, max(tel.PriorPromptTokens-in.Usage.CachedReadTokens, 0))
}

func int64PtrIf(ok bool, v int64) *int64 {
	if !ok {
		return nil
	}
	return &v
}

func int32PtrIfPositive(v int) *int32 {
	if v <= 0 {
		return nil
	}
	n := int32(v)
	return &n
}

func cacheCreation1hPtr(total, oneHour int) *int32 {
	clamped := min(max(oneHour, 0), max(total, 0))
	if clamped <= 0 {
		return nil
	}
	n := int32(clamped)
	return &n
}

func nonEmptyStringPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
