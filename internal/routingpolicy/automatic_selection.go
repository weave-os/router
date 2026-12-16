package routingpolicy

import (
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/taskarm"
	"weave-os/router/internal/router/turntype"
)

type SelectionContext struct {
	PolicyPin    bool
	Passthrough  bool
	TaskAssigned bool
	TaskArm      taskarm.Arm
}

func (route TurnRoute) AutomaticSelection(decision router.Decision, selection SelectionContext) bool {
	switch route.TurnType {
	case turntype.MainLoop, turntype.ToolResult, turntype.SubAgentDispatch:
	default:
		return false
	}
	if route.HardPinned || route.UserForced || decision.UserForcedModel() || selection.PolicyPin {
		return false
	}
	if route.UsageBypass || route.CallerModelPassthrough || selection.Passthrough {
		return false
	}
	if decision.Metadata != nil && decision.Metadata.PolicyPinHonoured {
		return false
	}
	return !selection.TaskAssigned || selection.TaskArm != taskarm.ArmControl
}
