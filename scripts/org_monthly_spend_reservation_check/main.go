package main

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"weave-os/router/cmd/logconfig"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/postgres"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	capMicros       int64 = 1_000_000
	boundMicros     int64 = 300_000
	concurrentCalls       = 200
)

func main() {
	logconfig.Configure()
	dsn := os.Getenv("ROUTER_TEST_DATABASE_URL")
	if dsn == "" {
		fmt.Println("ROUTER_TEST_DATABASE_URL not set; skipping live-DB org monthly spend reservation check")
		return
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		fail("parse database url", err)
	}
	if !loopbackHost(cfg.ConnConfig.Host) {
		fail("loopback guard", fmt.Errorf("refuse non-loopback database host %q", cfg.ConnConfig.Host))
	}
	cfg.MaxConns = 20
	cfg.MinConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		fail("connect", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		fail("ping", err)
	}
	if err := check(ctx, pool); err != nil {
		fail("reservation check", err)
	}
}

func fail(step string, err error) {
	fmt.Fprintf(os.Stderr, "FAIL: %s: %v\n", step, err)
	os.Exit(1)
}

func loopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

type burstClaim struct {
	id            uuid.UUID
	claimedMicros int64
}

type burstResult struct {
	admitted, refused, reserveErrs int64
	reserved                       int64
	claims                         []burstClaim
}

func check(ctx context.Context, pool *pgxpool.Pool) error {
	svc := billing.NewService(postgres.NewBillingRepo(pool))

	orgID := "org_reserve_" + uuid.NewString()[:8]
	fixture := postgres.NewOrgMonthlySpendCheckFixture(pool, orgID)
	defer func() {
		if err := fixture.Cleanup(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "cleanup: %v\n", err)
		}
	}()
	if err := fixture.CreateCap(ctx, capMicros); err != nil {
		return fmt.Errorf("seed cap: %w", err)
	}

	burst, err := burstClaims(ctx, svc, fixture, orgID)
	if err != nil {
		return err
	}
	fmt.Printf("org_id=%s cap_micros=%d bound_micros=%d concurrent_calls=%d\n", orgID, capMicros, boundMicros, concurrentCalls)
	fmt.Printf("admitted=%d refused=%d reserve_errors=%d reserved_micros=%d\n", burst.admitted, burst.refused, burst.reserveErrs, burst.reserved)
	if err := assertBurst(burst); err != nil {
		return err
	}
	if err := assertSaturated(ctx, svc, orgID); err != nil {
		return err
	}
	claims, err := assertReleaseReturnsHeadroom(ctx, svc, fixture, orgID, burst.claims)
	if err != nil {
		return err
	}
	if err := assertReleaseIsIdempotent(ctx, svc, fixture, claims); err != nil {
		return err
	}
	if err := releaseAll(ctx, svc, claims); err != nil {
		return err
	}
	if err := assertSweeperReclaimsStrandedHold(ctx, svc, fixture, pool, orgID); err != nil {
		return err
	}
	if err := assertPruneRemovesReleasedRows(ctx, svc, fixture, pool, orgID); err != nil {
		return err
	}
	if err := assertUncappedClaimsNothing(ctx, svc, pool); err != nil {
		return err
	}

	fmt.Println("RACE CLOSED: concurrent admissions bounded by the cap")
	return nil
}

func burstClaims(ctx context.Context, svc *billing.Service, fixture *postgres.OrgMonthlySpendCheckFixture, orgID string) (burstResult, error) {
	var admitted, refused, reserveErrs atomic.Int64
	var mu sync.Mutex
	var claims []burstClaim
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < concurrentCalls; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := svc.ReserveOrgMonthlySpend(ctx, orgID, boundMicros)
			if err != nil {
				reserveErrs.Add(1)
				return
			}
			if res.Reserved {
				admitted.Add(1)
				mu.Lock()
				claims = append(claims, burstClaim{id: res.ReservationID, claimedMicros: res.ClaimedMicros})
				mu.Unlock()
			} else {
				refused.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()

	reserved, err := fixture.Reserved(ctx)
	if err != nil {
		return burstResult{}, fmt.Errorf("read reserved: %w", err)
	}
	return burstResult{
		admitted:    admitted.Load(),
		refused:     refused.Load(),
		reserveErrs: reserveErrs.Load(),
		reserved:    reserved,
		claims:      claims,
	}, nil
}

func assertBurst(b burstResult) error {
	if b.reserveErrs != 0 {
		return fmt.Errorf("%d reserve calls errored; want 0", b.reserveErrs)
	}
	if b.admitted+b.refused != concurrentCalls {
		return fmt.Errorf("admitted+refused=%d, want %d (no call may be silently dropped)", b.admitted+b.refused, concurrentCalls)
	}
	if b.reserved > capMicros {
		return fmt.Errorf("reserved %d micros exceeds cap %d", b.reserved, capMicros)
	}
	if b.reserved != capMicros {
		return fmt.Errorf("reserved %d micros, want the full cap %d", b.reserved, capMicros)
	}
	wantRefusedMin := int64(concurrentCalls) - (capMicros/boundMicros + 1)
	if b.refused < wantRefusedMin {
		return fmt.Errorf("refused %d claims, want at least %d (the excess over headroom)", b.refused, wantRefusedMin)
	}
	if b.admitted < capMicros/boundMicros || b.admitted > capMicros/boundMicros+1 {
		return fmt.Errorf("admitted %d claims, want %d or %d (full bounds plus a possible clamped leftover)", b.admitted, capMicros/boundMicros, capMicros/boundMicros+1)
	}
	return nil
}

func assertSaturated(ctx context.Context, svc *billing.Service, orgID string) error {
	res, err := svc.ReserveOrgMonthlySpend(ctx, orgID, boundMicros)
	if err != nil {
		return fmt.Errorf("post-saturation reserve: %w", err)
	}
	if res.Reserved {
		return fmt.Errorf("a claim succeeded with no headroom left")
	}
	if res.ClaimedMicros != 0 {
		return fmt.Errorf("refused claim reported %d micros held, want 0", res.ClaimedMicros)
	}
	fmt.Println("cap saturated: further claims refused: ok")
	return nil
}

func assertReleaseReturnsHeadroom(ctx context.Context, svc *billing.Service, fixture *postgres.OrgMonthlySpendCheckFixture, orgID string, claims []burstClaim) ([]burstClaim, error) {
	if len(claims) < 2 {
		return nil, fmt.Errorf("the burst admitted %d claims; need at least 2 to release one and check the rest", len(claims))
	}
	reservedBefore, err := fixture.Reserved(ctx)
	if err != nil {
		return nil, fmt.Errorf("read reserved before release: %w", err)
	}
	if err := svc.ReleaseOrgMonthlySpend(ctx, claims[0].id); err != nil {
		return nil, fmt.Errorf("release: %w", err)
	}
	reservedAfter, err := fixture.Reserved(ctx)
	if err != nil {
		return nil, fmt.Errorf("read reserved after release: %w", err)
	}
	want := reservedBefore - claims[0].claimedMicros
	if reservedAfter != want {
		return nil, fmt.Errorf("reserved %d micros after the release, want %d (the release must free exactly the claim's %d micros)", reservedAfter, want, claims[0].claimedMicros)
	}
	afterRelease, err := svc.ReserveOrgMonthlySpend(ctx, orgID, boundMicros)
	if err != nil {
		return nil, fmt.Errorf("reserve after release: %w", err)
	}
	if !afterRelease.Reserved {
		return nil, fmt.Errorf("a claim after releasing a bound was refused; the release did not return headroom")
	}
	fmt.Println("release returns headroom: ok")
	return append(claims, burstClaim{id: afterRelease.ReservationID, claimedMicros: afterRelease.ClaimedMicros}), nil
}

func assertReleaseIsIdempotent(ctx context.Context, svc *billing.Service, fixture *postgres.OrgMonthlySpendCheckFixture, claims []burstClaim) error {
	if len(claims) < 2 {
		return fmt.Errorf("the burst admitted %d claims; need at least 2 to check a duplicate release", len(claims))
	}
	reservedBefore, err := fixture.Reserved(ctx)
	if err != nil {
		return fmt.Errorf("read reserved before the duplicate release: %w", err)
	}
	if err := svc.ReleaseOrgMonthlySpend(ctx, claims[0].id); err != nil {
		return fmt.Errorf("release the same claim twice: %w", err)
	}
	reservedAfter, err := fixture.Reserved(ctx)
	if err != nil {
		return fmt.Errorf("read reserved after the duplicate release: %w", err)
	}
	if reservedAfter != reservedBefore {
		return fmt.Errorf("reserved %d micros after a duplicate release, want %d (a repeat release must not free another claim)", reservedAfter, reservedBefore)
	}
	fmt.Println("duplicate release frees nothing: ok")
	return nil
}

func releaseAll(ctx context.Context, svc *billing.Service, claims []burstClaim) error {
	for _, claim := range claims {
		if err := svc.ReleaseOrgMonthlySpend(ctx, claim.id); err != nil {
			return fmt.Errorf("release %s: %w", claim.id, err)
		}
	}
	return nil
}

func assertSweeperReclaimsStrandedHold(ctx context.Context, svc *billing.Service, fixture *postgres.OrgMonthlySpendCheckFixture, pool *pgxpool.Pool, orgID string) error {
	claim, err := svc.ReserveOrgMonthlySpend(ctx, orgID, boundMicros)
	if err != nil {
		return fmt.Errorf("reserve for the sweep: %w", err)
	}
	if !claim.Reserved {
		return fmt.Errorf("a claim before the sweep was refused; nothing to reclaim")
	}
	if err := fixture.AgeReservation(ctx, claim.ReservationID, 3*time.Hour); err != nil {
		return fmt.Errorf("age the claim: %w", err)
	}
	reclaimed, err := postgres.NewOrgMonthlySpendReservationSweeper(pool).SweepExpired(ctx)
	if err != nil {
		return fmt.Errorf("sweep: %w", err)
	}
	if reclaimed < 1 {
		return fmt.Errorf("the sweep reclaimed %d holds, want at least 1", reclaimed)
	}
	reserved, err := fixture.Reserved(ctx)
	if err != nil {
		return fmt.Errorf("read reserved after the sweep: %w", err)
	}
	if reserved != 0 {
		return fmt.Errorf("reserved %d micros after the sweep, want 0 (the stranded hold was reclaimed)", reserved)
	}
	fmt.Println("sweeper reclaims a stranded hold: ok")
	return nil
}

func assertPruneRemovesReleasedRows(ctx context.Context, svc *billing.Service, fixture *postgres.OrgMonthlySpendCheckFixture, pool *pgxpool.Pool, orgID string) error {
	released, err := svc.ReserveOrgMonthlySpend(ctx, orgID, boundMicros)
	if err != nil {
		return fmt.Errorf("reserve for the prune: %w", err)
	}
	if !released.Reserved {
		return fmt.Errorf("a claim before the prune was refused; nothing to prune")
	}
	if err := svc.ReleaseOrgMonthlySpend(ctx, released.ReservationID); err != nil {
		return fmt.Errorf("release before the prune: %w", err)
	}
	if err := fixture.BackdateRelease(ctx, released.ReservationID, 30*24*time.Hour); err != nil {
		return fmt.Errorf("backdate the release: %w", err)
	}
	open, err := svc.ReserveOrgMonthlySpend(ctx, orgID, boundMicros)
	if err != nil {
		return fmt.Errorf("reserve an open claim: %w", err)
	}
	if !open.Reserved {
		return fmt.Errorf("the open claim was refused; the prune needs an open row to keep")
	}
	if _, err := postgres.NewOrgMonthlySpendReservationSweeper(pool).SweepExpired(ctx); err != nil {
		return fmt.Errorf("sweep: %w", err)
	}
	releasedSurvives, err := fixture.HasReservation(ctx, released.ReservationID)
	if err != nil {
		return fmt.Errorf("read the released row after the prune: %w", err)
	}
	if releasedSurvives {
		return fmt.Errorf("the backdated released row survived the prune")
	}
	openSurvives, err := fixture.HasReservation(ctx, open.ReservationID)
	if err != nil {
		return fmt.Errorf("read the open row after the prune: %w", err)
	}
	if !openSurvives {
		return fmt.Errorf("the open row was pruned; only released rows should be removed")
	}
	fmt.Println("prune removes released rows and keeps open ones: ok")
	return nil
}

func assertUncappedClaimsNothing(ctx context.Context, svc *billing.Service, pool *pgxpool.Pool) error {
	uncappedID := "org_reserve_uncapped_" + uuid.NewString()[:8]
	uncappedFixture := postgres.NewOrgMonthlySpendCheckFixture(pool, uncappedID)
	defer func() {
		if err := uncappedFixture.Cleanup(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "cleanup uncapped: %v\n", err)
		}
	}()
	uncapped, err := svc.ReserveOrgMonthlySpend(ctx, uncappedID, boundMicros)
	if err != nil {
		return fmt.Errorf("uncapped reserve: %w", err)
	}
	if uncapped.Capped {
		return fmt.Errorf("uncapped org reported Capped=true")
	}
	uncappedReserved, err := uncappedFixture.Reserved(ctx)
	if err != nil {
		return fmt.Errorf("read uncapped reserved: %w", err)
	}
	if uncappedReserved != 0 {
		return fmt.Errorf("uncapped org accrued %d micros", uncappedReserved)
	}
	fmt.Println("uncapped org claims nothing: ok")
	return nil
}
