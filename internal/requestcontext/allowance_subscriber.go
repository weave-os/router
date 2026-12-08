package requestcontext

import "context"

type allowanceSubscriberContextKey struct{}

type allowanceSubscriber struct {
	InstallationID string
	SubscriberID   string
}

func WithAllowanceSubscriber(ctx context.Context, installationID, subscriberID string) context.Context {
	if installationID == "" || subscriberID == "" {
		return ctx
	}
	return context.WithValue(ctx, allowanceSubscriberContextKey{}, allowanceSubscriber{InstallationID: installationID, SubscriberID: subscriberID})
}

func AllowanceSubscriberFrom(ctx context.Context, installationID string) string {
	resolved, ok := ctx.Value(allowanceSubscriberContextKey{}).(allowanceSubscriber)
	if !ok || installationID == "" || resolved.InstallationID != installationID {
		return ""
	}
	return resolved.SubscriberID
}
