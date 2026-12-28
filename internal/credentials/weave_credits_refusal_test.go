package credentials

import (
	"context"
	"testing"

	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWeaveCreditsRefusal_UnresolvedCallerOnSubscriberPlanNamesMemberIdentity(t *testing.T) {
	for _, plan := range []entitlement.Plan{entitlement.PlanMax, entitlement.PlanBoost} {
		t.Run(string(plan), func(t *testing.T) {
			ctx := entitlement.WithCallerSubscriber(entitlement.WithProductScope(context.Background(), plan), "")

			err := WeaveCreditsRefusal(ctx)

			require.ErrorIs(t, err, ErrWeaveCreditsDisabled)
			var missing *MissingSubscriberAllowanceError
			require.ErrorAs(t, err, &missing)
			assert.Equal(t, plan, missing.Plan)
			message := missing.UserMessage()
			assert.Contains(t, message, "X-Weave-User-Email")
			assert.Contains(t, message, "personal router key")
			switch plan {
			case entitlement.PlanMax:
				assert.Contains(t, message, "Max plan")
			case entitlement.PlanBoost:
				assert.Contains(t, message, "Boost plan")
			}
		})
	}
}

func TestWeaveCreditsRefusal_KeepsGenericWhenCallerOrPlanIsKnown(t *testing.T) {
	tests := []struct {
		name string
		ctx  context.Context
	}{
		{
			name: "resolved caller",
			ctx: entitlement.WithCallerSubscriber(
				entitlement.WithProductScope(context.Background(), entitlement.PlanMax),
				"11111111-1111-1111-1111-111111111111",
			),
		},
		{
			name: "caller resolution did not run",
			ctx:  entitlement.WithProductScope(context.Background(), entitlement.PlanMax),
		},
		{
			name: "unscoped request",
			ctx:  entitlement.WithCallerSubscriber(context.Background(), ""),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := WeaveCreditsRefusal(tc.ctx)

			require.ErrorIs(t, err, ErrWeaveCreditsDisabled)
			var missing *MissingSubscriberAllowanceError
			assert.NotErrorAs(t, err, &missing)
		})
	}
}
