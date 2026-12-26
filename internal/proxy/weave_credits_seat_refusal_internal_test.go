package proxy

import (
	"context"
	"net/http"
	"testing"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassifyDispatchError_MissingCallerSubscriberOnSubscriberPlanNamesMemberIdentity(t *testing.T) {
	for _, plan := range []entitlement.Plan{entitlement.PlanMax, entitlement.PlanBoost} {
		t.Run(string(plan), func(t *testing.T) {
			ctx := entitlement.WithCallerSubscriber(entitlement.WithProductScope(context.Background(), plan), "")
			err := credentials.WeaveCreditsRefusal(ctx)

			require.ErrorIs(t, err, credentials.ErrWeaveCreditsDisabled)
			class, ok := ClassifyDispatchError(err)
			require.True(t, ok)
			assert.Equal(t, ingress.DispatchErrorWeaveCreditsDisabled, class.Kind)
			assert.Equal(t, http.StatusPaymentRequired, class.Status)
			require.NotNil(t, class.Refusal)
			assert.Equal(t, "weave_credits_disabled", class.Refusal.Code)
			assert.Contains(t, class.Message, "X-Weave-User-Email")
			assert.Contains(t, class.Message, "personal router key")
		})
	}
}
