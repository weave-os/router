package requestcontext

import "context"

type allowanceSubscriberContextKey struct{}

type allowanceSubscriber struct {
	installationID string
	subscriberID   string
}

func WithAllowanceSubscriber(ctx context.Context, installationID, subscriberID string) context.Context {
	if installationID == "" || subscriberID == "" {
		return ctx
	}
	return context.WithValue(ctx, allowanceSubscriberContextKey{}, allowanceSubscriber{installationID: installationID, subscriberID: subscriberID})
}

func AllowanceSubscriberFrom(ctx context.Context, installationID string) string {
	resolved, _ := ctx.Value(allowanceSubscriberContextKey{}).(allowanceSubscriber)
	if resolved.installationID != installationID {
		return ""
	}
	return resolved.subscriberID
}
