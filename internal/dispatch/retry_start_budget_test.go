package dispatch_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
)

type retryStartBudgetCase struct {
	name              string
	firstAttemptTime  time.Duration
	useRetryAfter     bool
	retryPolicyTime   time.Duration
	cancelOnPolicy    bool
	resetTime         time.Duration
	cancelOnReset     bool
	lateWake          time.Duration
	retryPreparation  time.Duration
	retryPrepareFails bool
	wantSleep         []time.Duration
	wantPreparations  int
	wantRetry         bool
}

func TestRunDoesNotStartSameBindingRetriesAtOrAfterTheDeadline(t *testing.T) {
	cases := []retryStartBudgetCase{
		{
			name: "default delay would cross the deadline", firstAttemptTime: 9900 * time.Millisecond,
			wantPreparations: 1,
		},
		{
			name: "cleanup cancels after deadline rules out a wait", firstAttemptTime: 9900 * time.Millisecond,
			cancelOnReset: true, wantPreparations: 1,
		},
		{
			name: "default delay would land exactly on the deadline", firstAttemptTime: 9750 * time.Millisecond,
			wantPreparations: 1,
		},
		{
			name: "retry policy consumes the time left", firstAttemptTime: 3 * time.Second,
			useRetryAfter: true, retryPolicyTime: 4 * time.Second, wantPreparations: 1,
		},
		{
			name: "retry policy consumes the time left and cancels", firstAttemptTime: 3 * time.Second,
			useRetryAfter: true, retryPolicyTime: 4 * time.Second, cancelOnPolicy: true, wantPreparations: 1,
		},
		{
			name: "reset consumes the time left", firstAttemptTime: 3 * time.Second,
			useRetryAfter: true, resetTime: 4 * time.Second, wantPreparations: 1,
		},
		{
			name: "retry after wakes past the deadline", firstAttemptTime: 3 * time.Second,
			useRetryAfter: true, lateWake: 4 * time.Second,
			wantSleep: []time.Duration{4 * time.Second}, wantPreparations: 1,
		},
		{
			name: "retry preparation consumes the time left", firstAttemptTime: 3 * time.Second,
			retryPreparation: 7 * time.Second, wantSleep: []time.Duration{250 * time.Millisecond}, wantPreparations: 2,
		},
		{
			name: "late retry preparation fails", firstAttemptTime: 3 * time.Second,
			retryPreparation: 7 * time.Second, retryPrepareFails: true,
			wantSleep: []time.Duration{250 * time.Millisecond}, wantPreparations: 2,
		},
		{
			name: "default retry one millisecond inside the deadline", firstAttemptTime: 9749 * time.Millisecond,
			wantSleep: []time.Duration{250 * time.Millisecond}, wantPreparations: 2, wantRetry: true,
		},
		{
			name: "retry after fits comfortably", firstAttemptTime: 3 * time.Second,
			useRetryAfter: true, wantSleep: []time.Duration{4 * time.Second}, wantPreparations: 2, wantRetry: true,
		},
		{
			name: "upstream already consumed the retry budget", firstAttemptTime: 10 * time.Second,
			wantPreparations: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkRetryStartBudget(t, tc)
		})
	}
}

func checkRetryStartBudget(t *testing.T, tc retryStartBudgetCase) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	now := time.Unix(100, 0)
	var firstErr error = &providers.UpstreamErrorResponse{Status: http.StatusServiceUnavailable}
	var policy func(dispatch.Attempt, error, time.Duration) (time.Duration, bool)
	if tc.useRetryAfter {
		firstErr = rateLimited("4")
		retryDelay := dispatch.ThrottlePolicy{}.RetryDelay
		policy = func(a dispatch.Attempt, err error, waitLeft time.Duration) (time.Duration, bool) {
			now = now.Add(tc.retryPolicyTime)
			if tc.cancelOnPolicy {
				cancel()
			}
			return retryDelay(a, err, waitLeft)
		}
	}
	upstream := &fakeUpstream{errs: []error{firstErr}}
	events := &recorder{}
	var sleeps []time.Duration
	executor, err := dispatch.NewExecutor(
		dispatch.NewClients(map[string]providers.Client{providers.ProviderFireworks: upstream}),
		dispatch.WithClock(func() time.Time { return now }),
		dispatch.WithAttemptSink(events),
		dispatch.WithSleep(func(_ context.Context, delay time.Duration) error {
			sleeps = append(sleeps, delay)
			now = now.Add(delay + tc.lateWake)
			return nil
		}),
	)
	require.NoError(t, err)
	preparations := 0
	attempt := attemptWith([]byte(`{"model":"kimi-k2.5"}`))
	result, err := executor.Run(ctx, inference.InvocationRequest{}, fakePlan{selected: primary}, dispatch.Transport{
		Prepare: func(ctx context.Context, a dispatch.Attempt) (context.Context, error) {
			preparations++
			if a.SameBindingRetry > 0 {
				now = now.Add(tc.retryPreparation)
				if tc.retryPrepareFails {
					return ctx, errors.New("retry preparation failed")
				}
			}
			return ctx, nil
		},
		Attempt: func(ctx context.Context, a dispatch.Attempt, client providers.Client) error {
			if a.SameBindingRetry == 0 {
				now = now.Add(tc.firstAttemptTime)
			} else {
				now = now.Add(55 * time.Second)
			}
			return attempt(ctx, a, client)
		},
		Reset: func() {
			now = now.Add(tc.resetTime)
			if tc.cancelOnReset {
				cancel()
			}
		},
		Terminal: func(a dispatch.Attempt, _ error) bool {
			assert.Equal(t, 0, a.SameBindingRetry, "only the initial attempt can produce an upstream error in this fixture")
			return false
		},
		RetryDelay: policy,
	})

	assert.Equal(t, tc.wantSleep, sleeps)
	assert.Equal(t, tc.wantPreparations, preparations)
	require.NotEmpty(t, events.events)
	assert.Equal(t, inference.AttemptOutcomeFailed, events.events[0].Outcome)
	assert.Equal(t, tc.firstAttemptTime, events.events[0].Latency)
	if tc.wantRetry {
		require.NoError(t, err)
		assert.Equal(t, 2, result.Outcome.AttemptCount)
		assert.Len(t, upstream.models, 2)
		require.Len(t, events.events, 2)
		assert.Equal(t, inference.AttemptOutcomeServed, events.events[1].Outcome)
	} else {
		wantErr, wantReason := firstErr, dispatch.FailureReasonUpstreamStatus
		if tc.cancelOnPolicy || tc.cancelOnReset {
			wantErr, wantReason = context.Canceled, dispatch.FailureReasonCanceled
		}
		require.ErrorIs(t, err, wantErr)
		assert.Equal(t, wantReason, result.Summary.FallbackReason)
		assert.Equal(t, 1, result.Outcome.AttemptCount)
		assert.Len(t, upstream.models, 1)
		assert.Len(t, events.events, 1)
	}
}
