package middleware

import (
	"net/http"
	"strconv"
	"time"

	"weave-os/router/internal/subscriptions/entitlement"
)

const allowanceHeaderPrefix = "x-router-allowance-"

var allowanceHeaderWindows = []struct {
	name  string
	usage func(entitlement.Usage) entitlement.WindowUsage
}{
	{"monthly", func(u entitlement.Usage) entitlement.WindowUsage { return u.Billing }},
	{"weekly", func(u entitlement.Usage) entitlement.WindowUsage { return u.Weekly }},
	{"six-hour", func(u entitlement.Usage) entitlement.WindowUsage { return u.SixHour }},
}

func writeAllowanceHeaders(header http.Header, admission entitlement.Admission) {
	if admission.Outcome == entitlement.AdmissionNotSubscribed || admission.Plan == "" {
		return
	}
	header.Set(allowanceHeaderPrefix+"plan", string(admission.Plan))
	for _, window := range allowanceHeaderWindows {
		usage := window.usage(admission.Usage)
		remaining := max(usage.LimitUsdMicros-usage.ConsumedUsdMicros(), 0)
		header.Set(allowanceHeaderPrefix+window.name+"-remaining-usd", strconv.FormatFloat(float64(remaining)/1e6, 'f', 6, 64))
		if !usage.Period.End.IsZero() {
			header.Set(allowanceHeaderPrefix+window.name+"-resets-at", usage.Period.End.UTC().Format(time.RFC3339))
		}
	}
}
