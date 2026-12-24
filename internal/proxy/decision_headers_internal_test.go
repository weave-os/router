package proxy

import (
	"net/http"
	"testing"

	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/planner"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSwitchHeadersFollowAttempt(t *testing.T) {
	pick := router.Decision{Model: "fresh"}
	route := routingpolicy.TurnRoute{
		TurnType: turntype.ToolResult, PriorServedModel: "previous:high",
		Decision: pick, Fresh: pick, PrefixTrimmed: true,
		PlannerDecision: planner.Decision{Outcome: planner.OutcomeSwitch, Reason: planner.ReasonEVPositive},
	}
	write := switchHeaders(route, nil)
	require.NotNil(t, write)
	h := make(http.Header)
	write(h, "fresh")
	assert.Equal(t, "ev_positive", h.Get(requestcontext.HeaderRouterSwitchReason))
	assert.Equal(t, "history_trimmed", h.Get(requestcontext.HeaderRouterSwitchContext))
	write(h, "previous")
	assert.Empty(t, h.Get(requestcontext.HeaderRouterSwitchReason))
	assert.Empty(t, h.Get(requestcontext.HeaderRouterSwitchContext))

	route.TurnType = turntype.Compaction
	assert.Nil(t, switchHeaders(route, nil))
}
