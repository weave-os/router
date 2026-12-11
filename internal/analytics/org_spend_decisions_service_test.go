package analytics_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"weave-os/router/internal/analytics"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeOrgSpendRepo struct {
	rows  []analytics.OrgSpendDecision
	lastQ analytics.OrgSpendDecisionQuery
	calls int
	err   error
}

func (f *fakeOrgSpendRepo) GetOrgSpendDecisions(_ context.Context, q analytics.OrgSpendDecisionQuery) ([]analytics.OrgSpendDecision, error) {
	f.lastQ = q
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	out := make([]analytics.OrgSpendDecision, 0, q.Limit)
	for _, row := range f.rows {
		if row.CreatedAt.Before(q.Start) || !row.CreatedAt.Before(q.End) {
			continue
		}
		if !q.Cursor.IsZero() {
			after := q.Cursor
			if row.CreatedAt.Before(after.RecordedAt) ||
				(row.CreatedAt.Equal(after.RecordedAt) && row.ID <= after.ID) {
				continue
			}
		}
		out = append(out, row)
		if len(out) == q.Limit {
			break
		}
	}
	return out, nil
}

func orgSpendRow(id string, at time.Time) analytics.OrgSpendDecision {
	return analytics.OrgSpendDecision{
		ID:                id,
		OrganizationID:    "org-1",
		RequestID:         id,
		Kind:              analytics.OrgSpendDecisionAdmitted,
		UnitUSDMicros:     10_000,
		SpentUSDMicros:    500_000,
		ReservedUSDMicros: 10_000,
		HeadroomUSDMicros: 490_000,
		CreatedAt:         at,
	}
}

const (
	idA = "00000000-0000-4000-8000-00000000000a"
	idB = "00000000-0000-4000-8000-00000000000b"
	idC = "00000000-0000-4000-8000-00000000000c"
)

func TestOrgSpendDecisionService_PagesByKeyset(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	repo := &fakeOrgSpendRepo{rows: []analytics.OrgSpendDecision{
		orgSpendRow(idA, base),
		orgSpendRow(idB, base.Add(time.Second)),
		orgSpendRow(idC, base.Add(2*time.Second)),
	}}
	svc := analytics.NewOrgSpendDecisionService(repo, fixedNow(base.Add(30*24*time.Hour)))

	page, err := svc.Decisions(context.Background(), analytics.OrgSpendDecisionQuery{
		OrganizationID: "org-1",
		Start:          base,
		End:            base,
		Limit:          2,
	})
	require.NoError(t, err)
	require.Len(t, page.Decisions, 2)
	require.NotEmpty(t, page.NextCursor)
	// The service asks the repo for one extra row to detect a further page.
	assert.Equal(t, 3, repo.lastQ.Limit)
	assert.Equal(t, "org-1", repo.lastQ.OrganizationID)

	cursor, err := analytics.ParseOrgSpendDecisionCursor(page.NextCursor)
	require.NoError(t, err)
	assert.Equal(t, idB, cursor.ID)

	next, err := svc.Decisions(context.Background(), analytics.OrgSpendDecisionQuery{
		OrganizationID: "org-1",
		Start:          base,
		End:            base,
		Limit:          2,
		Cursor:         cursor,
	})
	require.NoError(t, err)
	require.Len(t, next.Decisions, 1)
	assert.Equal(t, idC, next.Decisions[0].ID)
	assert.Empty(t, next.NextCursor)
	assert.Equal(t, cursor, repo.lastQ.Cursor, "the cursor is forwarded to the repo")
}

func TestOrgSpendDecisionService_PagesAcrossSharedTimestamp(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	// Two rows share a timestamp; the id is the tie-break. Paging must neither
	// skip nor repeat either.
	repo := &fakeOrgSpendRepo{rows: []analytics.OrgSpendDecision{
		orgSpendRow(idA, base),
		orgSpendRow(idB, base),
		orgSpendRow(idC, base.Add(time.Second)),
	}}
	svc := analytics.NewOrgSpendDecisionService(repo, fixedNow(base.Add(30*24*time.Hour)))

	page, err := svc.Decisions(context.Background(), analytics.OrgSpendDecisionQuery{
		OrganizationID: "org-1", Start: base, End: base, Limit: 2,
	})
	require.NoError(t, err)
	require.Len(t, page.Decisions, 2)

	cursor, err := analytics.ParseOrgSpendDecisionCursor(page.NextCursor)
	require.NoError(t, err)

	next, err := svc.Decisions(context.Background(), analytics.OrgSpendDecisionQuery{
		OrganizationID: "org-1", Start: base, End: base, Limit: 2, Cursor: cursor,
	})
	require.NoError(t, err)
	require.Len(t, next.Decisions, 1)
	assert.Equal(t, idC, next.Decisions[0].ID)
}

func TestOrgSpendDecisionService_HoldsBackRecentRows(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	repo := &fakeOrgSpendRepo{}
	svc := analytics.NewOrgSpendDecisionService(repo, fixedNow(now))

	_, err := svc.Decisions(context.Background(), analytics.OrgSpendDecisionQuery{
		OrganizationID: "org-1",
		Start:          now.AddDate(0, 0, -1),
		End:            now,
	})
	require.NoError(t, err)
	// end advances a day then clamps to now-holdback, so the newest readable
	// instant is inside the holdback window, not "now".
	assert.Equal(t, now.Add(-analytics.OrgSpendDecisionHoldback), repo.lastQ.End)
}

func TestOrgSpendDecisionService_ReturnsRepoError(t *testing.T) {
	repo := &fakeOrgSpendRepo{err: errors.New("pg down")}
	svc := analytics.NewOrgSpendDecisionService(repo, fixedNow(time.Now()))
	_, err := svc.Decisions(context.Background(), analytics.OrgSpendDecisionQuery{
		OrganizationID: "org-1",
		Start:          time.Now().AddDate(0, 0, -2),
		End:            time.Now().AddDate(0, 0, -1),
	})
	assert.ErrorContains(t, err, "pg down")
}

func TestOrgSpendDecisionService_RejectsBadWindow(t *testing.T) {
	svc := analytics.NewOrgSpendDecisionService(&fakeOrgSpendRepo{}, fixedNow(time.Now()))
	_, err := svc.Decisions(context.Background(), analytics.OrgSpendDecisionQuery{
		OrganizationID: "org-1",
		Start:          time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		End:            time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(-time.Hour),
	})
	assert.ErrorIs(t, err, analytics.ErrOrgSpendWindowInvalid)
}

func TestOrgSpendDecisionService_MissingRepo(t *testing.T) {
	svc := analytics.NewOrgSpendDecisionService(nil, fixedNow(time.Now()))
	_, err := svc.Decisions(context.Background(), analytics.OrgSpendDecisionQuery{
		OrganizationID: "org-1",
		Start:          time.Now().Add(-time.Hour),
		End:            time.Now(),
	})
	assert.ErrorIs(t, err, analytics.ErrOrgSpendDecisionRepositoryMissing)
}

func TestOrgSpendDecisionCursor_RoundTrip(t *testing.T) {
	encoded := analytics.OrgSpendDecisionCursor{
		RecordedAt: time.Date(2026, 12, 5, 4, 3, 2, 1000, time.UTC),
		ID:         "00000000-0000-4000-8000-000000000001",
	}.String()
	decoded, err := analytics.ParseOrgSpendDecisionCursor(encoded)
	require.NoError(t, err)
	assert.Equal(t, "00000000-0000-4000-8000-000000000001", decoded.ID)
	assert.True(t, decoded.RecordedAt.Equal(time.Date(2026, 12, 5, 4, 3, 2, 1000, time.UTC)))
}

func TestOrgSpendDecisionCursor_RejectsNonUUIDID(t *testing.T) {
	token := analytics.OrgSpendDecisionCursor{
		RecordedAt: time.Date(2026, 12, 5, 4, 3, 2, 0, time.UTC),
		ID:         "not-a-uuid",
	}.String()
	_, err := analytics.ParseOrgSpendDecisionCursor(token)
	assert.ErrorIs(t, err, analytics.ErrOrgSpendCursorInvalid)
}
