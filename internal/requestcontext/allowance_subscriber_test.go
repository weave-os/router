package requestcontext

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAllowanceSubscriberIsScopedToTheResolvingInstallation(t *testing.T) {
	t.Parallel()

	ctx := WithAllowanceSubscriber(context.Background(), "installation-a", "subscriber-a")
	assert.Equal(t, "subscriber-a", AllowanceSubscriberFrom(ctx, "installation-a"))
	assert.Empty(t, AllowanceSubscriberFrom(ctx, "installation-b"))
	assert.Empty(t, AllowanceSubscriberFrom(ctx, ""))
	assert.Empty(t, AllowanceSubscriberFrom(context.Background(), "installation-a"))
	assert.Empty(t, AllowanceSubscriberFrom(WithAllowanceSubscriber(context.Background(), "installation-a", ""), "installation-a"))
}
