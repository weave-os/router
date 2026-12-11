package httputil

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestInitialOutputDeadline(t *testing.T) {
	const interval = time.Second
	for _, earlyOutput := range []bool{false, true} {
		name := "initial budget expires"
		if earlyOutput {
			name = "first mark switches to shorter budget"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				mark, stop := StartIdleWatchdogWithInitialTimeout(ctx, cancel, 4*interval, interval, ErrUpstreamOutputStall)
				defer stop()
				synctest.Wait()
				wait := 4 * interval
				if earlyOutput {
					time.Sleep(interval / 2)
					mark()
					wait = interval
				}
				time.Sleep(wait - time.Nanosecond)
				synctest.Wait()
				require.NoError(t, ctx.Err())
				time.Sleep(time.Nanosecond)
				synctest.Wait()
				require.ErrorIs(t, context.Cause(ctx), ErrUpstreamOutputStall)
			})
		})
	}
}
