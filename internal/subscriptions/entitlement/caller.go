package entitlement

import "context"

type callerSubscriberContextKey struct{}

func WithCallerSubscriber(ctx context.Context, subscriberID SubscriberID) context.Context {
	return context.WithValue(ctx, callerSubscriberContextKey{}, subscriberID)
}

func CallerSubscriberFromContext(ctx context.Context) (SubscriberID, bool) {
	subscriberID, resolved := ctx.Value(callerSubscriberContextKey{}).(SubscriberID)
	return subscriberID, resolved
}
