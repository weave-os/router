package router

type RouteThinkingType string

const (
	RouteThinkingDefault      RouteThinkingType = ""
	RouteThinkingDisabled     RouteThinkingType = "disabled"
	RouteThinkingBetweenTools RouteThinkingType = "between_tools"
)

func RouteThinkingOff(caps ModelSpec, thinkingOffRequested bool, effort string) (RouteThinkingType, string) {
	if len(caps.Reasoning().Levels) == 0 {
		effort = ""
	}
	if !thinkingOffRequested || !caps.Supports(CapAdaptiveThinking) {
		return RouteThinkingDefault, effort
	}
	switch caps.Reasoning().ThinkingOff {
	case ThinkingOffBetweenTools:
		return RouteThinkingBetweenTools, effortAtMostHigh(effort)
	case ThinkingOffAdaptiveLowEffort:
		if effort == "" {
			return RouteThinkingDefault, effortLow
		}
		return RouteThinkingDefault, effort
	default:
		return RouteThinkingDisabled, effortAtMostHigh(effort)
	}
}

func effortAtMostHigh(effort string) string {
	if HigherEffort(effort, effortHigh) != effortHigh {
		return effortHigh
	}
	return effort
}
