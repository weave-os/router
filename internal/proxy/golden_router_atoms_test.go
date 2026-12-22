package proxy_test

import (
	"context"
	"time"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

// goldenRouterAtomScenarios pin the branch inputs of the router atoms
// (effort hysteresis and usage-bypass coverage) so a move-only refactor of them
// stays byte-identical.
func goldenRouterAtomScenarios() []goldenScenario {
	return append(atomEffortHysteresisScenarios(), atomUsageBypassCoverageScenarios()...)
}

func atomHMM(model, group string, confidence float32, margin *float64) router.Decision {
	d := routingPolicyHMM(model, confidence)
	d.Metadata.PolicyGroup = group
	d.Metadata.ClassifierMargin = margin
	return d
}

func atomScenario(name string, setup routingPolicySetup, requests ...goldenRequest) goldenScenario {
	sc := routingPolicyScenario(name, setup, requests...)
	sc.name = "router_atom_" + name
	return sc
}

func atomEffort(model, effort, arm string, scores map[string]float32) router.Decision {
	d := atomHMM(model, "high", 0.9, nil)
	d.Effort = effort
	d.Metadata.SelectedRosterArmID = arm
	d.Metadata.ArmScores = scores
	return d
}

func atomEffortHysteresisScenarios() []goldenScenario {
	first, next := goldenRequest{body: routingPolicyFirstTurn}, goldenRequest{body: routingPolicyFollowUp("Now say bye")}
	scores := func(high, low float32) map[string]float32 {
		return map[string]float32{"golden-arm:high": high, "golden-arm:low": low}
	}
	scenario := func(name string, fresh router.Decision) goldenScenario {
		return atomScenario("effort_hysteresis_"+name, routingPolicySetup{
			turns: routingPolicyTurns(atomEffort(routingPolicyHigh, "high", "golden-arm:high", scores(0.6, 0.4)), fresh),
		}, first, next)
	}
	return []goldenScenario{
		scenario("challenger_score_slightly_above_incumbent", atomEffort(routingPolicyHigh, "low", "golden-arm:low", scores(0.5, 0.51))),
		scenario("challenger_score_far_above_incumbent", atomEffort(routingPolicyHigh, "low", "golden-arm:low", scores(0, 1.5))),
		scenario("missing_incumbent_score", atomEffort(routingPolicyHigh, "low", "golden-arm:low", map[string]float32{"golden-arm:low": 0.5})),
		scenario("fresh_model_differs_from_incumbent", atomEffort(routingPolicyMid, "low", "golden-arm:low", scores(0.5, 0.51))),
	}
}

func atomUsageBypassCoverageScenarios() []goldenScenario {
	const token = "sk-ant-oat01-golden-router-atom"
	threshold := 0.8
	configure := func(svc *proxy.Service, h *goldenHarness) *proxy.Service {
		svc = routingPolicySetup{turns: routingPolicyTurns(routingPolicyHMM(routingPolicyLow, 0.9))}.configure(svc, h)
		observer := usage.NewObserver([]byte("golden-salt"), 10*time.Minute, h.clock.Now)
		observer.Record(observer.Key([]byte(token)), usage.Snapshot{Primary: usage.Window{UsedPercent: 0.2, WindowMinutes: 300}})
		return svc.WithUsageObserver(observer)
	}
	ctx := func(ctx context.Context) context.Context {
		ctx = context.WithValue(ctx, credentials.AnthropicSubscriptionContextKey{}, token)
		ctx = flags.WithOverrides(ctx, flags.Overrides{Bools: map[flags.Key]bool{flags.KeyClaudeEnterpriseOnly: false}})
		return context.WithValue(ctx, requestcontext.InstallationUsageBypassContextKey{}, requestcontext.UsageBypassConfig{Enabled: true, Threshold: &threshold})
	}
	scenario := func(name, body string, decorators ...func(context.Context) context.Context) goldenScenario {
		return goldenScenario{name: "router_atom_usage_bypass_" + name, ingress: ingressAnthropic, upstreams: routingPolicyUpstreams(),
			requests: []goldenRequest{routingPolicyRequest(body, append([]func(context.Context) context.Context{ctx}, decorators...)...)}, configure: configure}
	}
	return []goldenScenario{
		scenario("uncatalogued_requested_model", `{"model":"golden-unknown-model","max_tokens":64,"messages":[{"role":"user","content":"Say hi"}]}`),
		scenario("non_anthropic_requested_model", `{"model":"`+routingPolicyTextOnly+`","max_tokens":64,"messages":[{"role":"user","content":"Say hi"}]}`),
		scenario("requested_model_outside_allowed_list", routingPolicyFirstTurn, routingPolicyAllowModels(routingPolicyLow)),
		scenario("requested_model_excluded", routingPolicyFirstTurn, routingPolicyExcludeModels(routingPolicyMid)),
		scenario("other_model_excluded", routingPolicyFirstTurn, routingPolicyExcludeModels(routingPolicyHigh)),
		scenario("anthropic_byok_key_present", routingPolicyFirstTurn, routingPolicyExternalKeys(byokKey(providers.ProviderAnthropic, "sk-ant-golden-atom", ""))),
	}
}
