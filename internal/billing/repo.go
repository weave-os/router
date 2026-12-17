package billing

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type Repo interface {
	GetBalance(ctx context.Context, orgID string) (balanceMicros int64, err error)

	HasActiveOverride(ctx context.Context, orgID string) (bool, error)

	DebitInference(ctx context.Context, p DebitParams) (balanceAfterMicros int64, err error)

	GetAPIKeySpend(ctx context.Context, apiKeyID string) (spentMicros int64, capMicros *int64, found bool, err error)

	GetUserMonthlySpendAndLimit(ctx context.Context, organizationID, routerUserID string) (spentMicros int64, limitMicros *int64, grantedMicros int64, err error)

	GetOrgMonthlySpendAndLimit(ctx context.Context, organizationID string) (spentMicros int64, limitMicros *int64, err error)

	ReserveOrgMonthlySpend(ctx context.Context, organizationID string, boundMicros int64) (OrgMonthlySpendReservationRow, error)

	ReleaseOrgMonthlySpend(ctx context.Context, reservationID uuid.UUID) error

	GetAutopayConfig(ctx context.Context, owner Owner) (enabled bool, thresholdMicros int64, err error)

	BillingTablesExist(ctx context.Context) (bool, error)
}

type OrgMonthlySpendReservationRow struct {
	HasCap         bool
	Reserved       bool
	ClaimedMicros  int64
	SpentMicros    int64
	ReservedMicros int64
	LimitUsdMicros *int64
	Bucket         time.Time
	ReservationID  uuid.UUID
}

type DebitParams struct {
	ServedAt           time.Time
	OrganizationID     string
	DeltaUsdMicros     int64
	NotionalCostMicros int64
	EntryType          string
	FeeUsdMicros       int64
	FeeEntryType       string
	RouterRequestID    string
	RouterModel        string
	APIKeyID           string
	DelegatedSessionID string
	DelegatedTaskID    string
	RouterUserID       string
	IdempotencyKey     string
}

type DelegatedSpendReader interface {
	GetDelegatedTokenSpend(ctx context.Context, issuerKeyID, sessionID, taskID string) (sessionSpentMicros, taskSpentMicros int64, err error)
}
