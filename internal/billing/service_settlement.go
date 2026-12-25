package billing

import (
	"context"
	"strings"
	"time"

	"weave-os/router/internal/subscriptions/entitlement"
	"weave-os/router/internal/usage"
)

type ServiceSelection struct {
	SharedKey        bool
	RequestStart     time.Time
	Provider         string
	Reason           string
	Automatic        bool
	Delivered        bool
	CredentialSource string
	FundingSource    string
	Usage            usage.Facts
}

type ServiceSettlement struct {
	AdmittedAt time.Time
	Facts      ServiceFacts
}

type ServiceFacts struct {
	SharedKey            bool                         `json:"shared_key"`
	RouterUserID         string                       `json:"router_user_id"`
	APIKeyID             string                       `json:"api_key_id"`
	SubscriberID         string                       `json:"subscriber_id"`
	RequestID            string                       `json:"request_id"`
	Model                string                       `json:"model"`
	RequestedModel       string                       `json:"requested_model"`
	Provider             string                       `json:"provider"`
	CredentialSource     string                       `json:"credential_source"`
	FundingSource        string                       `json:"funding_source"`
	SelectionReason      string                       `json:"selection_reason"`
	EntitlementPlan      entitlement.Plan             `json:"entitlement_plan"`
	EntitlementStatus    entitlement.AdmissionOutcome `json:"entitlement_status"`
	EntitlementVersion   int64                        `json:"entitlement_version"`
	ExclusionReason      string                       `json:"exclusion_reason"`
	Automatic            bool                         `json:"automatic"`
	LegacyFeeEnabled     bool                         `json:"legacy_fee_enabled"`
	HasOverride          bool                         `json:"has_override"`
	Delivered            bool                         `json:"delivered"`
	TokenFormat          string                       `json:"token_format"`
	InputTokens          int                          `json:"input_tokens"`
	CacheCreationTokens  int                          `json:"cache_creation_tokens"`
	CacheReadTokens      int                          `json:"cache_read_tokens"`
	OutputTokens         int                          `json:"output_tokens"`
	RawInputTokens       int                          `json:"raw_input_tokens"`
	RawOutputTokens      int                          `json:"raw_output_tokens"`
	ReasoningTokens      int                          `json:"reasoning_tokens"`
	InferenceDeltaMicros int64                        `json:"inference_delta_micros"`
	LegacyFeeMicros      int64                        `json:"legacy_fee_micros"`
}

func (s *Service) WithRouterServiceCapture(enabled bool) *Service {
	s.captureRouterService = enabled
	return s
}

func (s *Service) CapturesRouterService() bool {
	return s.captureRouterService
}

func (s *Service) serviceSettlement(ctx context.Context, p DebitInferenceParams, delta, fee int64, allowance bool) *ServiceSettlement {
	selection := p.Selection
	if !s.captureRouterService || selection == nil || p.IdempotencyKey == "" {
		return nil
	}
	admission := entitlement.AdmissionFromContext(ctx)
	if admission.AdmittedAt.IsZero() {
		admission.AdmittedAt = selection.RequestStart
		admission.Outcome = "unknown"
	}
	facts := ServiceFacts{
		RouterUserID: p.RouterUserID, APIKeyID: p.APIKeyID, RequestID: p.RouterRequestID,
		SubscriberID: string(admission.SubscriberID), EntitlementStatus: admission.Outcome,
		EntitlementPlan: admission.Plan, EntitlementVersion: admission.EntitlementVersion,
		Model: p.Model, RequestedModel: strings.ReplaceAll(p.RequestedModel, "\x00", "�"), Provider: selection.Provider,
		SelectionReason: strings.ReplaceAll(selection.Reason, "\x00", "�"), Automatic: selection.Automatic, Delivered: selection.Delivered,
		CredentialSource: selection.CredentialSource, FundingSource: selection.FundingSource,
		HasOverride: p.HasOverride, LegacyFeeEnabled: s.byokFeeRate != nil,
		InferenceDeltaMicros: delta, LegacyFeeMicros: -fee,
	}
	if selection.SharedKey && admission.SubscriberID == "" && admission.Outcome == "unknown" {
		facts.SharedKey = true
		facts.RouterUserID = ""
		facts.EntitlementStatus = entitlement.AdmissionNotSubscribed
	}
	if allowance {
		facts.FundingSource = "allowance"
	}
	facts.recordUsage(selection.Usage)
	facts.ExclusionReason = facts.exclusion()
	return &ServiceSettlement{AdmittedAt: admission.AdmittedAt.UTC(), Facts: facts}
}

func (f *ServiceFacts) recordUsage(u usage.Facts) {
	f.RawInputTokens = u.Input.Value
	f.RawOutputTokens = u.Output.Value
	f.ReasoningTokens = u.Reasoning.Value
	f.InputTokens = u.FreshInputTokens()
	f.OutputTokens = u.BilledOutputTokens()
	f.CacheCreationTokens = u.CacheWrite.Value
	f.CacheReadTokens = u.CacheRead.Value
	f.TokenFormat = "unknown"
	if !u.Present || !u.Input.Reported || !u.Output.Reported || u.Input.Value < 0 || u.Output.Value < 0 ||
		u.CacheWrite.Value < 0 || u.CacheRead.Value < 0 || u.Reasoning.Value < 0 || f.OutputTokens < 0 {
		return
	}
	switch u.InputBasis {
	case usage.InputInclusive:
		if u.Input.Value-u.CacheWrite.Value < u.CacheRead.Value {
			return
		}
	case usage.InputFresh:
	default:
		return
	}
	if u.OutputBasis != usage.OutputInclusive && u.OutputBasis != usage.OutputExcludesReasoning {
		return
	}
	if f.InputTokens == 0 && f.OutputTokens == 0 && f.CacheCreationTokens == 0 && f.CacheReadTokens == 0 {
		return
	}
	f.TokenFormat = "fresh_input_v1"
}

func (f ServiceFacts) exclusion() string {
	customerFunded := f.FundingSource == "customer_key" || f.FundingSource == "subscription" ||
		f.FundingSource == "subscription_overage" || f.FundingSource == "enterprise"
	switch {
	case f.LegacyFeeEnabled || f.LegacyFeeMicros != 0:
		return "legacy_fee"
	case f.HasOverride:
		return "billing_override"
	case !f.Delivered:
		return "delivery_unconfirmed"
	case !f.Automatic:
		return "not_automatic"
	case f.EntitlementStatus == entitlement.AdmissionCovered || f.EntitlementStatus == entitlement.AdmissionExhausted:
		return "seat"
	case f.FundingSource == "weave" || f.FundingSource == "allowance":
		return f.FundingSource
	case f.InferenceDeltaMicros != 0 || !customerFunded:
		return "funding_unverified"
	case f.EntitlementStatus != entitlement.AdmissionNotSubscribed || f.APIKeyID == "" || (!f.SharedKey && (f.SubscriberID == "" || f.RouterUserID == "")):
		return "identity_unverified"
	case f.TokenFormat == "unknown":
		return "usage_unverified"
	case f.Provider == "" || f.Model == "" || f.SelectionReason == "":
		return "decision_unverified"
	default:
		return ""
	}
}
