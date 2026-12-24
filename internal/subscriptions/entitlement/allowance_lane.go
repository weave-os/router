package entitlement

import (
	"time"

	"weave-os/router/internal/subscriptionlane"
)

var spentAllowancePeriods = map[subscriptionlane.Allowance]PeriodKind{
	subscriptionlane.AllowanceBillingSpent: PeriodKindBilling,
	subscriptionlane.AllowanceWeeklySpent:  PeriodKindWeekly,
	subscriptionlane.AllowanceSixHourSpent: PeriodKindSixHour,
}

func spentWindow(usage Usage, billing, weekly, sixHour Period, monthlyOnly bool) (PeriodKind, time.Time) {
	var resetsAt time.Time
	allowance := subscriptionlane.AllowanceUnspent
	windows := []struct {
		end   time.Time
		usage WindowUsage
		on    subscriptionlane.AllowanceEvent
	}{
		{end: billing.End, usage: usage.Billing, on: subscriptionlane.BillingWindowSpent},
		{end: weekly.End, usage: usage.Weekly, on: subscriptionlane.WeeklyWindowSpent},
		{end: sixHour.End, usage: usage.SixHour, on: subscriptionlane.SixHourWindowSpent},
	}
	if monthlyOnly {
		windows = windows[:1]
	}
	for _, window := range windows {
		if window.usage.ConsumedUsdMicros() >= window.usage.LimitUsdMicros {
			if window.end.After(resetsAt) {
				resetsAt = window.end
			}
			allowance = subscriptionlane.StepAllowance(allowance, window.on)
		}
	}
	return spentAllowancePeriods[allowance], resetsAt
}
