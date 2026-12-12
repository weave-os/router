package credentials

import (
	"context"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptions"
)

type ManagedSubscriptionUsage struct {
	GoogleSignInRetryServedPaid  bool
	GoogleSignInRetryCredentials *requestcontext.Credentials
	Served                       bool
	SubscriptionAttempted        bool
	CredentialSource             string
	OverageInUse                 bool
	SubscriptionAccountID        string
	SubscriptionOwnerID          string
	SubscriptionTier             auth.SubscriptionTier
	IntendedModel                string
	AttemptedAccounts            map[string]struct{}
	LeasedOutPools               map[string]struct{}
	QuotaExhaustedAccounts       map[string]time.Time
	QuotaExhaustedProviders      map[subscriptions.Provider]time.Time
	ThrottledAccounts            map[string]time.Time
	ThrottledProviders           map[subscriptions.Provider]time.Time
	UnavailableProviders         map[subscriptions.Provider]time.Time
	ClientAppRefused             bool
	Finished                     bool
	WinningCredentials           *requestcontext.Credentials
	ClaudeSubscriptionPlan       providers.SubscriptionPlan
	AttemptedClaudeCredentials   *requestcontext.Credentials
	ClaudePlanUnverified         bool
	CallerCredentialRejected     bool
	ClaudeEnterpriseCapRefused   bool
}

func WithManagedSubscriptionUsage(ctx context.Context) context.Context {
	if existing, _ := ctx.Value(ManagedSubscriptionUsageContextKey{}).(*ManagedSubscriptionUsage); existing != nil {
		return ctx
	}
	return context.WithValue(ctx, ManagedSubscriptionUsageContextKey{}, &ManagedSubscriptionUsage{})
}

type ManagedSubscriptionServedSnapshot struct {
	GoogleSignInRetryServedPaid  bool
	GoogleSignInRetryCredentials *requestcontext.Credentials
	Served                       bool
	CredentialSource             string
	OverageInUse                 bool
	SubscriptionAccountID        string
	SubscriptionOwnerID          string
	SubscriptionTier             auth.SubscriptionTier
	Finished                     bool
	WinningCredentials           *requestcontext.Credentials
}

func (u *ManagedSubscriptionUsage) ClearServed() {
	if u == nil {
		return
	}
	u.Served = false
	u.CredentialSource = ""
	u.OverageInUse = false
	u.SubscriptionAccountID = ""
	u.SubscriptionOwnerID = ""
	u.SubscriptionTier = ""
}

func (u *ManagedSubscriptionUsage) SaveServed() ManagedSubscriptionServedSnapshot {
	if u == nil {
		return ManagedSubscriptionServedSnapshot{}
	}
	return ManagedSubscriptionServedSnapshot{
		GoogleSignInRetryServedPaid:  u.GoogleSignInRetryServedPaid,
		GoogleSignInRetryCredentials: u.GoogleSignInRetryCredentials,
		Served:                       u.Served,
		CredentialSource:             u.CredentialSource,
		OverageInUse:                 u.OverageInUse,
		SubscriptionAccountID:        u.SubscriptionAccountID,
		SubscriptionOwnerID:          u.SubscriptionOwnerID,
		SubscriptionTier:             u.SubscriptionTier,
		Finished:                     u.Finished,
		WinningCredentials:           u.WinningCredentials,
	}
}

func (u *ManagedSubscriptionUsage) ResetServed() {
	if u == nil {
		return
	}
	u.ClearServed()
	u.GoogleSignInRetryServedPaid = false
	u.GoogleSignInRetryCredentials = nil
	u.Finished = false
	u.WinningCredentials = nil
}

func (u *ManagedSubscriptionUsage) RestoreServed(snap ManagedSubscriptionServedSnapshot) {
	if u == nil {
		return
	}
	u.GoogleSignInRetryServedPaid = snap.GoogleSignInRetryServedPaid
	u.GoogleSignInRetryCredentials = snap.GoogleSignInRetryCredentials
	u.Served = snap.Served
	u.CredentialSource = snap.CredentialSource
	u.OverageInUse = snap.OverageInUse
	u.SubscriptionAccountID = snap.SubscriptionAccountID
	u.SubscriptionOwnerID = snap.SubscriptionOwnerID
	u.SubscriptionTier = snap.SubscriptionTier
	u.Finished = snap.Finished
	u.WinningCredentials = snap.WinningCredentials
}
