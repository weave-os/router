package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"time"

	"weave-os/router/cmd/logconfig"
	"weave-os/router/internal/analytics"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/postgres"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	logconfig.Configure()
	dsn := os.Getenv("ROUTER_TEST_DATABASE_URL")
	if dsn == "" {
		fmt.Println("ROUTER_TEST_DATABASE_URL not set; skipping live-DB org spend decision check")
		return
	}
	if err := ensureLoopback(dsn); err != nil {
		fail("loopback guard", err)
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		fail("connect", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		fail("ping", err)
	}
	if err := check(ctx, pool); err != nil {
		fail("org spend decision check", err)
	}
}

func fail(step string, err error) {
	fmt.Fprintf(os.Stderr, "FAIL: %s: %v\n", step, err)
	os.Exit(1)
}

func ensureLoopback(dsn string) error {
	parsed, err := url.Parse(dsn)
	if err != nil || parsed.Hostname() == "" {
		return fmt.Errorf("cannot parse database url")
	}
	host := parsed.Hostname()
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return fmt.Errorf("refuse non-loopback database host %q", host)
	}
	return nil
}

func check(ctx context.Context, pool *pgxpool.Pool) error {
	orgID := "org_decisions_" + uuid.NewString()[:8]
	recorder := postgres.NewOrgSpendDecisionRecorder(pool)

	admittedID := "req-" + uuid.NewString()
	admittedRecord := billing.OrgSpendDecisionRecord{
		OrganizationID:    orgID,
		RequestID:         admittedID,
		Month:             monthStart(time.Now().UTC()),
		Kind:              billing.OrgSpendDecisionAdmitted,
		BoundUSDMicros:    25_000,
		UnitUSDMicros:     10_000,
		SpentUSDMicros:    100_000,
		ReservedUSDMicros: 10_000,
		LimitUSDMicros:    1_000_000,
		HeadroomUSDMicros: 890_000,
	}
	if err := recorder.RecordOrgSpendDecision(ctx, admittedRecord); err != nil {
		return fmt.Errorf("record admitted: %w", err)
	}
	refusedID := "req-refused-" + uuid.NewString()
	refusedRecord := billing.OrgSpendDecisionRecord{
		OrganizationID:    orgID,
		RequestID:         refusedID,
		Month:             monthStart(time.Now().UTC()),
		Kind:              billing.OrgSpendDecisionRefused,
		BoundUSDMicros:    250_000,
		UnitUSDMicros:     0,
		SpentUSDMicros:    995_000,
		ReservedUSDMicros: 0,
		LimitUSDMicros:    1_000_000,
		HeadroomUSDMicros: 5_000,
	}
	if err := recorder.RecordOrgSpendDecision(ctx, refusedRecord); err != nil {
		return fmt.Errorf("record refused: %w", err)
	}

	future := time.Now().UTC().Add(time.Hour)
	svc := analytics.NewOrgSpendDecisionService(postgres.NewOrgSpendDecisionRepo(pool), func() time.Time { return future })
	page, err := svc.Decisions(ctx, analytics.OrgSpendDecisionQuery{
		OrganizationID: orgID,
		Start:          future.AddDate(0, 0, -1),
		End:            future,
		Limit:          10,
	})
	if err != nil {
		return fmt.Errorf("export: %w", err)
	}
	fmt.Printf("org_id=%s decisions=%d\n", orgID, len(page.Decisions))
	if len(page.Decisions) != 2 {
		return fmt.Errorf("exported %d decisions, want 2", len(page.Decisions))
	}

	byRequest := map[string]analytics.OrgSpendDecision{}
	for _, d := range page.Decisions {
		byRequest[d.RequestID] = d
		limit := int64(-1)
		if d.LimitUSDMicros != nil {
			limit = *d.LimitUSDMicros
		}
		fmt.Printf("  kind=%s request_id=%s unit=%d spent=%d reserved=%d limit=%d headroom=%d\n",
			d.Kind, d.RequestID, d.UnitUSDMicros, d.SpentUSDMicros, d.ReservedUSDMicros, limit, d.HeadroomUSDMicros)
	}
	if err := assertCounters(byRequest[admittedID], admittedRecord); err != nil {
		return fmt.Errorf("admitted row: %w", err)
	}
	if err := assertCounters(byRequest[refusedID], refusedRecord); err != nil {
		return fmt.Errorf("refused row: %w", err)
	}
	if err := assertMonthBucketSurvivesRollover(ctx, pool, recorder, orgID); err != nil {
		return err
	}
	fmt.Println("EXPORT OK: admitted and refused decisions round-trip with their counters intact")
	return nil
}

func assertMonthBucketSurvivesRollover(ctx context.Context, pool *pgxpool.Pool, recorder *postgres.OrgSpendDecisionRecorder, orgID string) error {
	requestID := "req-rollover-" + uuid.NewString()
	admitted := monthStart(time.Now().UTC())
	previousMonth := admitted.AddDate(0, -1, 0)
	record := billing.OrgSpendDecisionRecord{
		OrganizationID:    orgID,
		RequestID:         requestID,
		Month:             previousMonth,
		Kind:              billing.OrgSpendDecisionAdmitted,
		BoundUSDMicros:    25_000,
		UnitUSDMicros:     10_000,
		SpentUSDMicros:    100_000,
		ReservedUSDMicros: 0,
		LimitUSDMicros:    1_000_000,
		HeadroomUSDMicros: 900_000,
	}
	if err := recorder.RecordOrgSpendDecision(ctx, record); err != nil {
		return fmt.Errorf("record rollover decision: %w", err)
	}
	var stored time.Time
	if err := pool.QueryRow(ctx,
		"SELECT month FROM router.org_monthly_spend_decisions WHERE organization_id=$1 AND request_id=$2",
		orgID, requestID,
	).Scan(&stored); err != nil {
		return fmt.Errorf("read rollover month: %w", err)
	}
	if !stored.UTC().Equal(previousMonth) {
		return fmt.Errorf("decision admitted in %s recorded under %s; the write must keep the admission month",
			previousMonth.Format("2006-01-02"), stored.UTC().Format("2006-01-02"))
	}
	fmt.Println("month bucket survives UTC rollover: ok")
	return nil
}

func monthStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func assertCounters(got analytics.OrgSpendDecision, want billing.OrgSpendDecisionRecord) error {
	if got.OrganizationID == "" {
		return fmt.Errorf("row for request %s was not exported", want.RequestID)
	}
	if string(got.Kind) != want.Kind {
		return fmt.Errorf("kind=%s want %s", got.Kind, want.Kind)
	}
	if !got.Month.Equal(want.Month) {
		return fmt.Errorf("month=%s want %s", got.Month.Format("2006-01-02"), want.Month.Format("2006-01-02"))
	}
	if got.BoundUSDMicros != want.BoundUSDMicros {
		return fmt.Errorf("bound=%d want %d", got.BoundUSDMicros, want.BoundUSDMicros)
	}
	if got.UnitUSDMicros != want.UnitUSDMicros {
		return fmt.Errorf("unit=%d want %d", got.UnitUSDMicros, want.UnitUSDMicros)
	}
	if got.SpentUSDMicros != want.SpentUSDMicros {
		return fmt.Errorf("spent=%d want %d", got.SpentUSDMicros, want.SpentUSDMicros)
	}
	if got.ReservedUSDMicros != want.ReservedUSDMicros {
		return fmt.Errorf("reserved=%d want %d", got.ReservedUSDMicros, want.ReservedUSDMicros)
	}
	if got.HeadroomUSDMicros != want.HeadroomUSDMicros {
		return fmt.Errorf("headroom=%d want %d", got.HeadroomUSDMicros, want.HeadroomUSDMicros)
	}
	if got.LimitUSDMicros == nil || *got.LimitUSDMicros != want.LimitUSDMicros {
		return fmt.Errorf("limit=%v want %d", got.LimitUSDMicros, want.LimitUSDMicros)
	}
	return nil
}
