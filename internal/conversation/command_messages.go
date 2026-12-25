package conversation

import (
	"fmt"
	"net/url"

	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/translate"
)

const (
	sessionPageURLPrefix         = "https://app.weaveos.com/home/router/sessions/"
	subscriptionsSettingsPageURL = "https://app.weaveos.com/home/router/settings/subscriptions"
)

func RouterSessionMessage(sessionID, prefix string, format translate.Format) string {
	if sessionID == "" {
		const detail = "no session id on this request. This client did not send one, so its turns are not correlated in router telemetry."
		if format == translate.FormatOpenAI {
			return "Weave Router: " + detail
		}
		return "✦ **Weave Router** → " + detail + "\n\n"
	}
	hint := prefix + "router-feedback"
	sessionURL := sessionPageURLPrefix + url.PathEscape(sessionID)
	if format == translate.FormatOpenAI {
		return fmt.Sprintf("Weave Router: session id: %s. Open it at %s. Quote it in support requests; %s attaches feedback to this session.", sessionID, sessionURL, hint)
	}
	return fmt.Sprintf("✦ **Weave Router** → session id: `%s` · open it at %s · quote it in support requests; `%s` attaches feedback to this session\n\n", sessionID, sessionURL, hint)
}

func RouterHelpMessage(clientApp string, format translate.Format) string {
	prefix := requestcontext.DirectivePrefix(clientApp)
	if prefix == "" {
		prefix = "/"
	}
	var subagentHelp string
	if supportsWeaveSubagents(clientApp, format) {
		subagentHelp = "  " + prefix + "weave-subagents on|off    Follow the picker in this chat and route subagents automatically\n"
	}
	body := fmt.Sprintf(
		"Automatically picks the best model for each turn across your connected subscriptions and providers.\n\n"+
			"Commands:\n"+
			"  %srouter-status              Check if routing is on/off and view session status (CLI hook)\n"+
			"  %srouter-on / %srouter-off   Turn Weave Router on or off (CLI hook; takes effect next launch)\n"+
			"  %slist-models                List models you can pin\n"+
			"  %sforce-model <model> (%sfm) Pin this session to a model (optional :low/:medium/:high/:max)\n"+
			"  %sforce-parent <model>       Pin only this parent thread while subagents route automatically\n"+
			subagentHelp+"  %sunforce-model (%sufm)       Clear an active pin and resume automatic routing\n"+
			"  %srouter-feedback (%srf)     Rate or report a routing decision (e.g. %srf+ or %srf- too slow)\n"+
			"  %srouter-session             Show this session's ID and dashboard link\n"+
			"  %srouter-help                Show this help summary\n\n"+
			"Manage subscriptions and org model settings: %s",
		prefix,
		prefix, prefix,
		prefix,
		prefix, prefix,
		prefix,
		prefix, prefix,
		prefix, prefix, prefix, prefix,
		prefix,
		prefix,
		subscriptionsSettingsPageURL,
	)
	if format == translate.FormatOpenAI {
		return "Weave Router: " + body
	}
	return "✦ **Weave Router** → " + body + "\n\n"
}

func RouterFeedbackAck(format translate.Format, rating string) string {
	verdict := ""
	switch rating {
	case translate.RouterFeedbackRatingUp:
		verdict = " 👍"
	case translate.RouterFeedbackRatingDown:
		verdict = " 👎"
	}
	if format == translate.FormatOpenAI {
		return "Weave Router: Feedback recorded" + verdict + ". Thank you."
	}
	return "✦ **Weave Router** → Feedback recorded" + verdict + ". Thank you.\n\n"
}
