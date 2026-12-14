package main

import "time"

const (
	replicaSubscriptionStartupBudget       = 2 * time.Minute
	policyReleaseSubscriptionStartupBudget = 30 * time.Second
)
