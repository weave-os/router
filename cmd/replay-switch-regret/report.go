package main

import (
	"errors"

	"weave-os/router/internal/routingpolicy"
)

type namedRule struct {
	name string
	rule routingpolicy.SwitchRule
}

func (r namedRule) replay(session *routingpolicy.SwitchSession) routingpolicy.SwitchReplay {
	if r.rule == nil {
		return session.ReplaySelected()
	}
	return session.Replay(r.rule)
}

type worstSession struct {
	FirstLine int     `json:"first_line"`
	Role      string  `json:"role"`
	Turns     int     `json:"turns"`
	CostUSD   float64 `json:"cost_usd"`
	RegretUSD float64 `json:"regret_usd"`
}

type ruleReport struct {
	Rule                   string        `json:"rule"`
	CostUSD                float64       `json:"cost_usd"`
	BenchmarkUSD           float64       `json:"seen_model_benchmark_usd"`
	RegretUSD              float64       `json:"regret_usd"`
	RegretShare            float64       `json:"regret_share_of_cost"`
	Switches               int           `json:"switches"`
	BelowPickTurns         int           `json:"below_pick_turns"`
	LowerBoundOnlySessions int           `json:"benchmark_lower_bound_only_sessions"`
	WorstSession           *worstSession `json:"worst_session,omitempty"`
}

func (r *ruleReport) add(logged loggedSession, replay routingpolicy.SwitchReplay) {
	r.CostUSD += replay.CostUSD
	r.BenchmarkUSD += replay.Benchmark.CostUSD
	r.RegretUSD += replay.RegretUSD()
	r.Switches += replay.Switches
	r.BelowPickTurns += replay.BelowPickTurns
	if r.CostUSD > 0 {
		r.RegretShare = r.RegretUSD / r.CostUSD
	}
	if !replay.Benchmark.Exact {
		r.LowerBoundOnlySessions++
	}
	if replay.RegretUSD() > 0 && (r.WorstSession == nil || replay.RegretUSD() > r.WorstSession.RegretUSD) {
		r.WorstSession = &worstSession{
			FirstLine: logged.firstLine, Role: logged.id.Role, Turns: len(logged.records),
			CostUSD: replay.CostUSD, RegretUSD: replay.RegretUSD(),
		}
	}
}

type excluded struct {
	InterleavedSessions int `json:"interleaved_sessions"`
	UnratedSessions     int `json:"unrated_model_sessions"`
	TooLongSessions     int `json:"too_long_sessions"`
	Turns               int `json:"turns_in_excluded_sessions"`
	SideRequests        int `json:"side_requests"`
	DuplicateRequests   int `json:"duplicate_requests"`
	OtherLines          int `json:"other_log_lines"`
}

func (e *excluded) addSession(logged loggedSession, reason error) error {
	switch {
	case errors.Is(reason, routingpolicy.ErrSwitchReplayInterleaved):
		e.InterleavedSessions++
	case errors.Is(reason, routingpolicy.ErrSwitchReplayUnrated):
		e.UnratedSessions++
	case errors.Is(reason, routingpolicy.ErrSwitchReplayTooLong):
		e.TooLongSessions++
	default:
		return reason
	}
	e.Turns += len(logged.records)
	return nil
}

type report struct {
	InputSHA256 string       `json:"input_sha256"`
	Sessions    int          `json:"sessions"`
	Turns       int          `json:"turns"`
	Excluded    excluded     `json:"excluded"`
	Rules       []ruleReport `json:"rules"`
	Limitations []string     `json:"limitations"`
}

func replay(log shadowLog, rules []namedRule) (report, error) {
	output := report{
		InputSHA256: log.inputSHA256,
		Excluded:    excluded{SideRequests: log.sideRequests, DuplicateRequests: log.duplicates, OtherLines: log.otherLines},
		Limitations: []string{
			"Costs are the router's own predicted turn costs, not billed amounts; every rule and the benchmark use the same prices and cache model.",
			"Classifier picks, prompt sizes and timing are held fixed; a different model would have produced different later turns.",
			"cost_gate_selection is the model the cost gate chose before dispatch; a later rescue can replace it and a failed request never serves, so it is not a record of what served.",
			"The log does not record which models were eligible on a turn. The benchmark is relaxed: it may use any model the session has already seen, and a replayed horizon may hold one, on turns where it was not eligible; regret is a way to compare rules, not a saving that was available.",
			"The benchmark stays at or above the lower of the pick's and the rule's catalog tier; tier is a coarse stand-in for answer quality.",
			"A session that starts mid-conversation with a warm cache is priced as if its first model had just served, because the log does not record the cache's age.",
			"Parallel threads that share a session key are only detected when the message count drops; threads whose counts keep rising are replayed as one session.",
			"The benchmark is computed per rule, so compare cost_usd between rules only alongside below_pick_turns.",
			"Turns that skip the cost gate are not logged and appear as gaps.",
		},
	}
	for _, named := range rules {
		output.Rules = append(output.Rules, ruleReport{Rule: named.name})
	}
	for _, logged := range log.sessions {
		session, err := routingpolicy.NewSwitchSession(logged.turns())
		if err != nil {
			if err := output.Excluded.addSession(logged, err); err != nil {
				return report{}, err
			}
			continue
		}
		output.Sessions++
		output.Turns += len(logged.records)
		for i, named := range rules {
			output.Rules[i].add(logged, named.replay(session))
		}
	}
	if output.Sessions == 0 {
		return report{}, errors.New("input has no router.switch_shadow session that can be replayed")
	}
	return output, nil
}
