package routingpolicy

import "weave-os/router/internal/router/catalog"

type StandInPassthroughInput struct {
	ClientModelPassthrough      bool
	PolicyPassthroughOrAssigned bool
	BlindExperimentActive       bool
	ModelID                     string
	ClaudeCodeSubAgent          bool
	RouteSubagents              bool
}

func ShouldClearClientModelPassthrough(in StandInPassthroughInput) bool {
	if !in.ClientModelPassthrough || !in.ClaudeCodeSubAgent {
		return false
	}
	if in.PolicyPassthroughOrAssigned || in.BlindExperimentActive {
		return false
	}
	return in.RouteSubagents || in.ModelID == catalog.WeaveAutoSubagentStandInModel
}
