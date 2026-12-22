package auth

import (
	"context"
	"errors"
)

const MaxRouteRequestsPerMinute = 10_000_000

var ErrInvalidRouteRequestsPerMinute = errors.New("route requests per minute must be between 1 and 10000000")

func (s *Service) SetInstallationRouteRequestsPerMinute(ctx context.Context, installationID string, perMinute *int) error {
	if perMinute != nil && (*perMinute <= 0 || *perMinute > MaxRouteRequestsPerMinute) {
		return ErrInvalidRouteRequestsPerMinute
	}
	if err := s.installations.UpdateRouteRequestsPerMinute(ctx, installationID, perMinute); err != nil {
		return err
	}
	s.invalidateInstallation(installationID)
	return nil
}
