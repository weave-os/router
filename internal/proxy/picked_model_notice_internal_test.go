package proxy

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

func TestPickedModelNoticeSilentWhenWeaveAutoWouldStillPassThrough(t *testing.T) {
	authService := auth.NewService(nil, nil, nil, nil, nil, nil, time.Now).WithRoutingPolicies(routingPolicyStub{mode: auth.RoutingPolicyAssigned, assigned: true}, nil)
	ctx, err := authService.WithRoutingPolicy(context.Background(), "installation")
	require.NoError(t, err)
	ctx, err = authService.WithRoutingAssignment(ctx, "installation", "user")
	require.NoError(t, err)
	ctx = auth.WithClientModelPassthrough(ctx)
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-opus-5","max_tokens":16,"tools":[{"name":"read_file","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"synthetic task"}]}`))
	require.NoError(t, err)
	res := routingpolicy.TurnRoute{CallerModelPassthrough: true, TurnType: turntype.MainLoop}

	require.True(t, pickedModelNoticeDue(ctx, res, env, "claude-opus-5", conversation.UserNoticeLedger{}), "an assigned user who picked a model routes again on Weave Auto")
	inPassthroughArm := context.WithValue(ctx, auth.BlindExperimentContextKey{}, auth.BlindExperimentState{Active: true, Arm: auth.BlindExperimentArmPassthrough})
	require.False(t, pickedModelNoticeDue(inPassthroughArm, res, env, "claude-opus-5", conversation.UserNoticeLedger{}), "the experiment passthrough arm still serves Weave Auto as-is")
}
