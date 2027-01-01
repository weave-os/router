package dispatch

import (
	"context"
	"log/slog"
	"net/http"
	"slices"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/translate"
)

type EarlyStopRedo struct {
	Gate     *EarlyStopGate
	Prelude  *PreludeBuffer
	Header   http.Header
	Log      *slog.Logger
	Target   router.Decision
	Build    func(ctx context.Context, target router.Decision) (UpstreamAttempt, []catalog.ProviderBinding, string, EffortResolution, context.Context, error)
	Dispatch func(ctx context.Context, target router.Decision, bindings []catalog.ProviderBinding, attempt UpstreamAttempt) (int, error)
	Served   *EarlyStopServed
}

type EarlyStopServed struct {
	Decision                        *router.Decision
	Bindings                        *[]catalog.ProviderBinding
	Marker                          *string
	WinnerIdx                       *int
	Extractor                       **telemetry.UsageExtractor
	Summary                         *translate.ResponseSummary
	ReqStats                        *providers.RequestMutationStats
	FastServed                      *bool
	Effort                          *EffortResolution
	SubscriptionStateWinnerProvider *string
}

type EarlyStopServedSnapshot struct {
	Decision                        router.Decision
	Bindings                        []catalog.ProviderBinding
	Marker                          string
	WinnerIdx                       int
	Extractor                       *telemetry.UsageExtractor
	Summary                         translate.ResponseSummary
	ReqStats                        providers.RequestMutationStats
	FastServed                      bool
	Effort                          EffortResolution
	SubscriptionStateWinnerProvider string
}

func (p *EarlyStopServed) Save() EarlyStopServedSnapshot {
	snap := EarlyStopServedSnapshot{
		Decision: *p.Decision, Bindings: slices.Clone(*p.Bindings), Marker: *p.Marker, WinnerIdx: *p.WinnerIdx,
		Extractor: *p.Extractor, Summary: *p.Summary, ReqStats: *p.ReqStats, FastServed: *p.FastServed, Effort: *p.Effort,
	}
	if p.SubscriptionStateWinnerProvider != nil {
		snap.SubscriptionStateWinnerProvider = *p.SubscriptionStateWinnerProvider
	}
	return snap
}

func (p *EarlyStopServed) Restore(s EarlyStopServedSnapshot) {
	*p.Decision, *p.Bindings, *p.Marker, *p.WinnerIdx = s.Decision, slices.Clone(s.Bindings), s.Marker, s.WinnerIdx
	*p.Extractor, *p.Summary, *p.ReqStats, *p.FastServed, *p.Effort = s.Extractor, s.Summary, s.ReqStats, s.FastServed, s.Effort
	if p.SubscriptionStateWinnerProvider != nil {
		*p.SubscriptionStateWinnerProvider = s.SubscriptionStateWinnerProvider
	}
}
