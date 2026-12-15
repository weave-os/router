package auth

import (
	"context"
	"fmt"
)

func (s *Service) SetInstallationPreferredProvider(ctx context.Context, externalID, installationID, provider string, allowed map[string]struct{}) error {
	if provider != "" {
		if _, ok := allowed[provider]; !ok {
			return fmt.Errorf("%w: %q", ErrUnknownProvider, provider)
		}
	}
	if err := s.installations.UpdatePreferredProvider(ctx, externalID, installationID, provider); err != nil {
		return err
	}
	s.invalidateInstallation(installationID)
	return nil
}
