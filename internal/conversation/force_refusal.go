package conversation

import (
	"fmt"
	"strings"
)

type ForceRefusalCause string

const (
	RefusedByRequestList  ForceRefusalCause = "request list"
	RefusedByOrgList      ForceRefusalCause = "org list"
	RefusedByPlan         ForceRefusalCause = "plan"
	RefusedByInstallation ForceRefusalCause = "excluded"
	RefusedUnfunded       ForceRefusalCause = "credits"
	RefusedNoGatewayAlias ForceRefusalCause = "no alias"
	RefusedByGateway      ForceRefusalCause = "not served"
	RefusedUnreachable    ForceRefusalCause = "no access"
	refusedOther          ForceRefusalCause = "other"
)

type ForceRefusal struct {
	Cause  ForceRefusalCause
	Reason string
}

var forceRefusalHelp = []struct {
	cause ForceRefusalCause
	help  string
}{
	{RefusedByRequestList, "not in this request's x-weave-allowed-models header. Ask the client or gateway operator to review the list."},
	{RefusedByOrgList, "not on your organization's allowed-model list. Ask an admin to add the model."},
	{RefusedByPlan, "not included in your plan. Pick a model your plan covers."},
	{RefusedByInstallation, "excluded on this installation. Ask the router operator to check model and provider restrictions."},
	{RefusedUnfunded, "Weave credits are off and no funded provider is reachable for this model. Check your provider access and funding settings."},
	{RefusedNoGatewayAlias, "no gateway alias is configured for this model. Ask an admin to add one."},
	{RefusedByGateway, "the gateway reports this model is unavailable. Check the alias or pick another model."},
	{RefusedUnreachable, "this key can't reach a provider for the model. Check provider keys, subscriptions and usage limits."},
	{refusedOther, "no specific cause is recorded. Force one to see why."},
}

func refusalCounts(models []ForceableModel) map[ForceRefusalCause]int {
	known := make(map[ForceRefusalCause]bool, len(forceRefusalHelp))
	for _, h := range forceRefusalHelp {
		known[h.cause] = true
	}
	counts := make(map[ForceRefusalCause]int)
	for _, m := range models {
		switch {
		case !m.Refused:
		case known[m.RefusalCause]:
			counts[m.RefusalCause]++
		default:
			counts[refusedOther]++
		}
	}
	return counts
}

func refusalTag(m ForceableModel, counts map[ForceRefusalCause]int) string {
	if !m.Refused || len(counts) < 2 {
		return ""
	}
	if counts[m.RefusalCause] == 0 {
		return " - " + string(refusedOther)
	}
	return " - " + string(m.RefusalCause)
}

func refusalFooter(counts map[ForceRefusalCause]int) string {
	var b strings.Builder
	for _, h := range forceRefusalHelp {
		if n := counts[h.cause]; n > 0 {
			fmt.Fprintf(&b, "\n- %d refused (%s): %s", n, h.cause, h.help)
		}
	}
	return b.String()
}
