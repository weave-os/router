package analytics

import (
	"context"
	"errors"
	"time"
)

const (
	OrgSpendDecisionDefaultLimit  = 1000
	OrgSpendDecisionMaxLimit      = 10000
	OrgSpendDecisionMaxWindowDays = 92
	OrgSpendDecisionHoldback      = 60 * time.Second
)

var (
	ErrOrgSpendWindowInvalid = errors.New("start and end must be UTC dates (YYYY-MM-DD) with start <= end")
	ErrOrgSpendWindowTooWide = errors.New("start and end must be at most 92 days apart")
)

type OrgSpendDecisionKind string

const (
	OrgSpendDecisionAdmitted OrgSpendDecisionKind = "admitted"
	OrgSpendDecisionRefused  OrgSpendDecisionKind = "refused"
)

type OrgSpendDecisionQuery struct {
	OrganizationID string
	Start          time.Time
	End            time.Time
	Cursor         OrgSpendDecisionCursor
	Limit          int
}

type OrgSpendDecision struct {
	ID                string
	OrganizationID    string
	APIKeyID          *string
	RequestID         string
	Month             time.Time
	Kind              OrgSpendDecisionKind
	BoundUSDMicros    int64
	UnitUSDMicros     int64
	SpentUSDMicros    int64
	ReservedUSDMicros int64
	LimitUSDMicros    *int64
	HeadroomUSDMicros int64
	CreatedAt         time.Time
	ServedModel       *string
	ServedProvider    *string
	RequestedModel    *string
	EstimatedInTokens *int64
	InputTokens       *int64
	OutputTokens      *int64
	ActualCostMicros  *int64
}

type OrgSpendDecisionRepository interface {
	GetOrgSpendDecisions(ctx context.Context, q OrgSpendDecisionQuery) ([]OrgSpendDecision, error)
}

type OrgSpendDecisionPage struct {
	Decisions  []OrgSpendDecision
	NextCursor string
}

func ValidateOrgSpendDecisionWindow(start, end time.Time) error {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return ErrOrgSpendWindowInvalid
	}
	if end.Sub(start) > OrgSpendDecisionMaxWindowDays*24*time.Hour {
		return ErrOrgSpendWindowTooWide
	}
	return nil
}
