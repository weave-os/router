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

func (in StandInPassthroughInput) PolicyBlocksRouting() bool {
	return in.PolicyPassthroughOrAssigned || in.BlindExperimentActive
}

func ShouldClearClientModelPassthrough(in StandInPassthroughInput) bool {
	if !in.ClientModelPassthrough || !in.ClaudeCodeSubAgent {
		return false
	}
	if in.PolicyBlocksRouting() {
		return false
	}
	return in.RouteSubagents || in.ModelID == catalog.WeaveAutoSubagentStandInModel
}
