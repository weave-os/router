package analytics

import (
	"context"
	"errors"
	"time"
)

var ErrOrgSpendDecisionRepositoryMissing = errors.New("org spend decision repository not configured")

type OrgSpendDecisionService struct {
	repo OrgSpendDecisionRepository
	now  func() time.Time
}

func NewOrgSpendDecisionService(repo OrgSpendDecisionRepository, now func() time.Time) *OrgSpendDecisionService {
	if now == nil {
		now = time.Now
	}
	return &OrgSpendDecisionService{repo: repo, now: now}
}

func (s *OrgSpendDecisionService) Decisions(ctx context.Context, q OrgSpendDecisionQuery) (OrgSpendDecisionPage, error) {
	if s.repo == nil {
		return OrgSpendDecisionPage{}, ErrOrgSpendDecisionRepositoryMissing
	}
	if err := ValidateOrgSpendDecisionWindow(q.Start, q.End); err != nil {
		return OrgSpendDecisionPage{}, err
	}
	q.End = readableEnd(q.End, s.now())
	if !q.End.After(q.Start) {
		return OrgSpendDecisionPage{Decisions: []OrgSpendDecision{}}, nil
	}
	pageSize := q.Limit
	if pageSize <= 0 {
		pageSize = OrgSpendDecisionDefaultLimit
	}
	if pageSize > OrgSpendDecisionMaxLimit {
		pageSize = OrgSpendDecisionMaxLimit
	}
	q.Limit = pageSize + 1

	rows, err := s.repo.GetOrgSpendDecisions(ctx, q)
	if err != nil {
		return OrgSpendDecisionPage{}, err
	}
	page := OrgSpendDecisionPage{Decisions: rows}
	if len(rows) > pageSize {
		page.Decisions = rows[:pageSize]
		last := page.Decisions[len(page.Decisions)-1]
		page.NextCursor = OrgSpendDecisionCursor{RecordedAt: last.CreatedAt, ID: last.ID}.String()
	}
	return page, nil
}

func readableEnd(requestedEnd time.Time, now time.Time) time.Time {
	end := requestedEnd.AddDate(0, 0, 1)
	if cutoff := now.UTC().Add(-OrgSpendDecisionHoldback); end.After(cutoff) {
		return cutoff
	}
	return end
}
