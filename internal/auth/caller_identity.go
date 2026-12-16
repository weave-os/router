package auth

import (
	"context"

	"weave-os/router/internal/observability"
)

type Caller struct {
	Email              string
	AccountID          string
	DisplayName        string
	SessionID          string
	CredentialIdentity string
	InternalTest       bool
}

func (c Caller) credentialIdentity(apiKeyID string) string {
	if c.CredentialIdentity != "" {
		return c.CredentialIdentity
	}
	return apiKeyID
}

func ResolveUserFromContext(ctx context.Context, authSvc *Service, installation *Installation, apiKey *APIKey, caller Caller) context.Context {
	return withBlindExperimentSession(ResolveUserIdentityFromContext(ctx, authSvc, installation, apiKey, caller), authSvc, installation, apiKey, caller)
}

func withBlindExperimentSession(ctx context.Context, authSvc *Service, installation *Installation, apiKey *APIKey, caller Caller) context.Context {
	if authSvc == nil || installation == nil {
		return ctx
	}
	if caller.InternalTest {
		return ctx
	}
	apiKeyID := ""
	if apiKey != nil {
		apiKeyID = apiKey.ID
	}
	sessionKey := BlindExperimentSessionSubjectKey(caller.credentialIdentity(apiKeyID), caller.SessionID)
	return authSvc.WithBlindExperimentSession(ctx, installation.ID, sessionKey)
}

func ResolveUserIdentityFromContext(ctx context.Context, authSvc *Service, installation *Installation, apiKey *APIKey, caller Caller) context.Context {
	if caller.InternalTest {
		return ctx
	}
	log := observability.FromContext(ctx)
	if authSvc == nil || installation == nil {
		log.Info("ResolveUserFromContext bailout",
			"reason", "nil_dep",
			"authsvc_nil", authSvc == nil,
			"installation_nil", installation == nil,
		)
		return ctx
	}
	ctx = observability.WithClientSessionID(ctx, caller.SessionID)
	if caller.Email == "" && caller.AccountID == "" {
		if apiKey != nil && apiKey.CredentialSubjectID != "" {
			return authSvc.ResolveAndStashKeyOwner(ctx, installation.ID, apiKey.CredentialSubjectID, caller.DisplayName)
		}
		if apiKey != nil && apiKey.ID != "" {
			return authSvc.ResolveAndStashUnidentifiedKeyUser(ctx, installation.ID, apiKey.ID)
		}
		log.Info("ResolveUserFromContext bailout",
			"reason", "no_identity_signal",
			"installation_id", installation.ID,
		)
		return ctx
	}
	if caller.Email == "" && apiKey != nil && apiKey.CredentialSubjectID != "" {
		if ownerEmail := authSvc.ResolveKeyOwnerEmail(ctx, installation.ID, apiKey.CredentialSubjectID); ownerEmail != "" {
			return authSvc.ResolveAndStashUser(ctx, installation.ID, ownerEmail, "", caller.DisplayName)
		}
		return authSvc.resolveAndStashUser(ctx, installation.ID, "", caller.AccountID, apiKey.CredentialSubjectID, caller.DisplayName)
	}
	log.Debug("ResolveUserFromContext dispatch",
		"installation_id", installation.ID,
		"email_present", caller.Email != "",
		"account_present", caller.AccountID != "",
		"name_present", caller.DisplayName != "",
	)
	return authSvc.ResolveAndStashUser(ctx, installation.ID, caller.Email, caller.AccountID, caller.DisplayName)
}

func ResolveRoutingAssignment(ctx context.Context, authSvc *Service, installation *Installation, caller Caller) (context.Context, error) {
	if caller.InternalTest {
		return ctx, nil
	}
	if authSvc == nil || installation == nil || RoutingPolicyFrom(ctx).Mode != RoutingPolicyAssigned {
		return ctx, nil
	}
	routerUserID, _ := ctx.Value(UserIDContextKey{}).(string)
	if routerUserID == "" && (caller.Email != "" || caller.AccountID != "") {
		return ctx, ErrRoutingPolicyUnavailable
	}
	return authSvc.WithRoutingAssignment(ctx, installation.ID, routerUserID)
}

func (s *Service) ResolveAndStashUser(ctx context.Context, installationID, email, claudeAccountUUID, displayName string) context.Context {
	return s.resolveAndStashUser(ctx, installationID, email, claudeAccountUUID, "", displayName)
}

func (s *Service) resolveAndStashUser(ctx context.Context, installationID, email, claudeAccountUUID, credentialSubjectID, displayName string) context.Context {
	log := observability.FromContext(ctx)
	if s.users == nil || installationID == "" {
		log.Info("ResolveAndStashUser bailout", "reason", "nil_users_or_empty_inst", "users_nil", s.users == nil, "inst_empty", installationID == "")
		return ctx
	}
	if email == "" && claudeAccountUUID == "" {
		log.Info("ResolveAndStashUser bailout", "reason", "no_identity_signal", "installation_id", installationID)
		return ctx
	}

	identityKey := userIdentityKey(email, claudeAccountUUID, credentialSubjectID)
	if cached, ok := s.userCache.Get(installationID, identityKey); ok {
		log.Debug("ResolveAndStashUser cache hit", "installation_id", installationID, "user_id", cached)
		return s.withUserSettings(ctx, installationID, cached)
	}

	var namePtr *string
	if displayName != "" {
		namePtr = &displayName
	}

	log.Debug("ResolveAndStashUser upsert", "installation_id", installationID, "email_present", email != "", "account_present", claudeAccountUUID != "", "subject_present", credentialSubjectID != "", "name_present", namePtr != nil)
	var user *User
	var err error
	if email != "" {
		var accountPtr *string
		if claudeAccountUUID != "" {
			accountPtr = &claudeAccountUUID
		}
		user, err = s.users.UpsertByEmail(ctx, UpsertUserParams{
			InstallationID:    installationID,
			Email:             email,
			ClaudeAccountUUID: accountPtr,
			DisplayName:       namePtr,
		})
	} else {
		var subjectPtr *string
		if credentialSubjectID != "" {
			subjectPtr = &credentialSubjectID
		}
		user, err = s.users.UpsertByAccountUUID(ctx, UpsertUserByAccountUUIDParams{
			InstallationID:      installationID,
			ClaudeAccountUUID:   claudeAccountUUID,
			CredentialSubjectID: subjectPtr,
			DisplayName:         namePtr,
		})
	}
	if err != nil {
		observability.FromContext(ctx).Warn(
			"Failed to resolve router user",
			"installation_id", installationID,
			"err", err,
		)
		return ctx
	}
	s.userCache.Set(installationID, identityKey, user.ID)
	log.Debug("ResolveAndStashUser upsert ok", "installation_id", installationID, "user_id", user.ID)
	return s.withUserSettings(ctx, installationID, user.ID)
}

func (s *Service) ResolveAndStashKeyOwner(ctx context.Context, installationID, credentialSubjectID, displayName string) context.Context {
	var optionalName *string
	if displayName != "" {
		optionalName = &displayName
	}
	return s.resolveAndStashScopedUser(ctx, installationID, "subject:"+credentialSubjectID, func() (*User, error) {
		return s.users.UpsertByCredentialSubject(ctx, UpsertUserByCredentialSubjectParams{
			InstallationID:      installationID,
			CredentialSubjectID: credentialSubjectID,
			DisplayName:         optionalName,
		})
	})
}

func userIdentityKey(email, claudeAccountUUID, credentialSubjectID string) string {
	if email != "" {
		return "email:" + email
	}
	if credentialSubjectID != "" {
		return "account-subject:" + claudeAccountUUID + "\x00" + credentialSubjectID
	}
	return "account:" + claudeAccountUUID
}
