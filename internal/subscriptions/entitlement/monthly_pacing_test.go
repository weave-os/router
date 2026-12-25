package entitlement_test

import (
	"testing"
	"time"

	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/stretchr/testify/require"
)

func TestMaxMonthlyPacing(t *testing.T) {
	current := activeEntitlement()
	current.BillingPeriod.Start = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	current.BillingPeriod.End = current.BillingPeriod.Start.AddDate(0, 1, 0)
	current.EffectiveAt = current.BillingPeriod.Start
	current.ProjectedAt = current.EffectiveAt
	for _, tc := range []struct {
		day            int
		spend, session int64
		period         entitlement.PeriodKind
		reset          time.Time
	}{
		{12, 9_900_000, maxSixHour, entitlement.PeriodKindSixHour, time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)},
		{13, maxWeekly, 100_000, entitlement.PeriodKindWeekly, time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)},
	} {
		t.Run(string(tc.period), func(t *testing.T) {
			now := time.Date(2026, 12, tc.day, 9, 30, 0, 0, time.UTC)
			usage := &fakeAllowances{billingFinal: tc.spend, weeklyFinal: tc.spend, sixHourFinal: tc.session}
			svc := newService(&fakeEntitlements{current: current, found: true}, usage).WithClock(func() time.Time { return now })
			paced, err := svc.Admit(t.Context(), testSubscriber)
			require.NoError(t, err)
			require.Equal(t, entitlement.AdmissionExhausted, paced.Outcome)
			require.Equal(t, tc.period, paced.ExhaustedPeriod)
			require.Equal(t, tc.reset, paced.ResetsAt)

			monthly, err := svc.WithMaxMonthlyOnly(true).Admit(t.Context(), testSubscriber)
			require.NoError(t, err)
			require.Equalf(t, entitlement.AdmissionCovered, monthly.Outcome, "spent=%d/%d blocked=%s reset=%s", tc.spend, maxMonthly, monthly.ExhaustedPeriod, monthly.ResetsAt)
			require.Equal(t, maxMonthly, monthly.Coverage.BillingLimitUsdMicros)
			require.Equal(t, tc.spend, monthly.Coverage.WeeklyUsedUsdMicros)
			require.Equal(t, tc.session, monthly.Coverage.SixHourUsedUsdMicros)
		})
	}
}

func TestMaxMonthlyPacingHonorsProratedCapAcrossRenewal(t *testing.T) {
	current := activeEntitlement()
	current.BillingPeriod.End = testNow.Add(time.Minute)
	current.MonthlyAllowanceUsdMicros = maxMonthly / 2
	projection := &fakeEntitlements{current: current, found: true}
	usage := &fakeAllowances{
		billingFinal: current.MonthlyAllowanceUsdMicros - 1, billingReserved: 1,
		weeklyFinal:  current.MonthlyAllowanceUsdMicros,
		sixHourFinal: current.MonthlyAllowanceUsdMicros,
	}
	svc := newService(projection, usage).WithMaxMonthlyOnly(true)
	spent, err := svc.Admit(t.Context(), testSubscriber)
	require.NoError(t, err)
	require.Equal(t, entitlement.AdmissionExhausted, spent.Outcome)
	require.Equal(t, entitlement.PeriodKindBilling, spent.ExhaustedPeriod)
	require.Equal(t, current.BillingPeriod.End, spent.ResetsAt)
	require.Empty(t, spent.Coverage)

	svc.WithClock(func() time.Time { return current.BillingPeriod.End })
	expired, err := svc.Admit(t.Context(), testSubscriber)
	require.NoError(t, err)
	require.Equal(t, entitlement.AdmissionNotSubscribed, expired.Outcome)

	renewed := &projection.current
	renewed.Version++
	renewed.BillingPeriod.Start = current.BillingPeriod.End
	renewed.BillingPeriod.End = current.BillingPeriod.End.AddDate(0, 1, 0)
	renewed.EffectiveAt = renewed.BillingPeriod.Start
	*usage = fakeAllowances{sixHourFinal: current.MonthlyAllowanceUsdMicros}
	admission, err := svc.Admit(t.Context(), testSubscriber)
	require.NoError(t, err)
	require.Equal(t, entitlement.AdmissionCovered, admission.Outcome)

	settlement := servedSettlement()
	settlement.Coverage = admission.Coverage
	require.NoError(t, svc.Settle(t.Context(), settlement))
	require.Len(t, usage.reservations, 1)
	hold := usage.reservations[0]
	require.NoError(t, hold.Validate())
	require.Equal(t, current.MonthlyAllowanceUsdMicros, hold.BillingLimitUsdMicros)
	require.Equal(t, current.MonthlyAllowanceUsdMicros, hold.WeeklyLimitUsdMicros)
	require.Equal(t, usage.sixHourFinal+current.MonthlyAllowanceUsdMicros, hold.SixHourLimitUsdMicros, "the prior period must not make the renewed six-hour row look exhausted")
}

func TestMaxMonthlyPacingKeepsBoostWindows(t *testing.T) {
	current := activeEntitlement()
	current.Plan = entitlement.PlanBoost
	current.MonthlyAllowanceUsdMicros = 200_000_000
	current.NominalMonthlyAllowanceUsdMicros = current.MonthlyAllowanceUsdMicros
	usage := &fakeAllowances{billingFinal: 40_000_000, weeklyFinal: 40_000_000}
	svc := newService(&fakeEntitlements{current: current, found: true}, usage).WithMaxMonthlyOnly(true)
	spent, err := svc.Admit(t.Context(), testSubscriber)
	require.NoError(t, err)
	require.Equal(t, entitlement.PeriodKindWeekly, spent.ExhaustedPeriod)
	require.Equal(t, int64(40_000_000), spent.Usage.Weekly.LimitUsdMicros)
	require.Equal(t, int64(6_451_612), spent.Usage.SixHour.LimitUsdMicros)
}
