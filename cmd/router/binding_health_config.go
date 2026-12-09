package main

import (
	"time"

	"weave-os/router/internal/dispatch"
)

const (
	envBindingNotFoundCooldownSeconds     = "ROUTER_BINDING_NOT_FOUND_COOLDOWN_SECONDS"
	defaultBindingNotFoundCooldownSeconds = 900
)

func bindingNotFoundCooldownFromEnv() time.Duration {
	return time.Duration(parseEnvNonNegativeInt(envBindingNotFoundCooldownSeconds, defaultBindingNotFoundCooldownSeconds)) * time.Second
}

func bindingHealthFromEnv() *dispatch.BindingHealth {
	return dispatch.NewBindingHealth(bindingNotFoundCooldownFromEnv(), time.Now)
}
