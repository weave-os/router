package auth

import (
	"errors"

	"github.com/golang-jwt/jwt/v5"
)

type RejectionReason string

const (
	RejectionInvalidToken               RejectionReason = "invalid_token"
	RejectionInvalidPrefix              RejectionReason = "invalid_prefix"
	RejectionUnknownAPIKey              RejectionReason = "unknown_api_key"
	RejectionWrongKeyScope              RejectionReason = "wrong_key_scope"
	RejectionPersonalCredentialRequired RejectionReason = "personal_credential_required"
	RejectionMalformedToken             RejectionReason = "malformed_token"
	RejectionTokenTooLarge              RejectionReason = "token_too_large"
	RejectionNoIssuersConfigured        RejectionReason = "no_issuers_configured"
	RejectionUnknownIssuer              RejectionReason = "unknown_issuer"
	RejectionDisallowedAlgorithm        RejectionReason = "disallowed_algorithm"
	RejectionMissingKID                 RejectionReason = "missing_kid"
	RejectionUnknownKID                 RejectionReason = "unknown_kid"
	RejectionBadSignature               RejectionReason = "bad_signature"
	RejectionBadIssuer                  RejectionReason = "bad_issuer"
	RejectionBadAudience                RejectionReason = "bad_audience"
	RejectionExpired                    RejectionReason = "expired"
	RejectionIssuedInFuture             RejectionReason = "issued_in_future"
	RejectionNotYetValid                RejectionReason = "not_yet_valid"
	RejectionMissingClaim               RejectionReason = "missing_claim"
	RejectionLifetimeExceedsMax         RejectionReason = "lifetime_exceeds_max"
	RejectionSubjectNotAllowed          RejectionReason = "subject_not_allowed"
	RejectionSessionIssuerUnbound       RejectionReason = "session_issuer_unbound"
)

type RejectionError struct {
	Reason   RejectionReason
	Sentinel error
}

func (e *RejectionError) Error() string { return e.Sentinel.Error() + ": " + string(e.Reason) }

func (e *RejectionError) Unwrap() error { return e.Sentinel }

func rejectToken(reason RejectionReason) error {
	return &RejectionError{Reason: reason, Sentinel: ErrInvalidToken}
}

func RejectionReasonOf(err error) RejectionReason {
	var rejection *RejectionError
	if errors.As(err, &rejection) {
		return rejection.Reason
	}
	switch {
	case errors.Is(err, ErrInvalidPrefix):
		return RejectionInvalidPrefix
	case errors.Is(err, ErrWrongKeyScope):
		return RejectionWrongKeyScope
	case errors.Is(err, ErrPersonalCredentialRequired):
		return RejectionPersonalCredentialRequired
	default:
		return RejectionInvalidToken
	}
}

func jwtRejectionReason(err error) RejectionReason {
	switch {
	case errors.Is(err, jwt.ErrTokenMalformed):
		return RejectionMalformedToken
	case errors.Is(err, jwt.ErrTokenSignatureInvalid):
		return RejectionBadSignature
	case errors.Is(err, jwt.ErrTokenExpired):
		return RejectionExpired
	case errors.Is(err, jwt.ErrTokenUsedBeforeIssued):
		return RejectionIssuedInFuture
	case errors.Is(err, jwt.ErrTokenNotValidYet):
		return RejectionNotYetValid
	case errors.Is(err, jwt.ErrTokenInvalidAudience):
		return RejectionBadAudience
	case errors.Is(err, jwt.ErrTokenInvalidIssuer):
		return RejectionBadIssuer
	case errors.Is(err, jwt.ErrTokenRequiredClaimMissing):
		return RejectionMissingClaim
	default:
		return RejectionInvalidToken
	}
}
