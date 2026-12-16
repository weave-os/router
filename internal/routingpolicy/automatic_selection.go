package routingpolicy

import (
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/taskarm"
	"weave-os/router/internal/router/turntype"
)

type SelectionContext struct {
	ForcedCluster bool
	PolicyPin     bool
	Passthrough   bool
	TaskAssigned  bool
	TaskArm       taskarm.Arm
}

func (r TurnRoute) AutomaticSelection(decision router.Decision, selection SelectionContext) bool {
	switch r.TurnType {
	case turntype.MainLoop, turntype.ToolResult, turntype.SubAgentDispatch:
	default:
		return false
	}
	if r.HardPinned || r.UserForced || decision.UserForcedModel() || selection.PolicyPin {
		return false
	}
	if r.UsageBypass || r.CallerModelPassthrough || selection.Passthrough {
		return false
	}
	forcedCluster := selection.ForcedCluster
	if metadata := decision.Metadata; metadata != nil {
		if metadata.PolicyPinHonoured {
			return false
		}
		if metadata.SelectionTrace != nil && metadata.SelectionTrace.OverrideReason == router.SelectionOverrideForceCluster {
			forcedCluster = true
		}
	}
	if !selection.TaskAssigned {
		return !forcedCluster
	}
	return selection.TaskArm != taskarm.ArmControl
}
