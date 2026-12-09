package sessionpin

import (
	"context"
	"crypto/sha256"
	"time"

	"github.com/google/uuid"
)

const ResponseDigestLen = sha256.Size

type ResponseSessionStore interface {
	LinkResponseSession(ctx context.Context, installationID uuid.UUID, responseDigest [ResponseDigestLen]byte, sessionKey [SessionKeyLen]byte, ttl time.Duration) error
	ResponseSession(ctx context.Context, installationID uuid.UUID, responseDigest [ResponseDigestLen]byte) (sessionKey [SessionKeyLen]byte, found bool, err error)
}

func ResponseDigest(credentialIdentity, responseID string) [ResponseDigestLen]byte {
	return sha256.Sum256([]byte("responses:" + credentialIdentity + "\x00" + responseID))
}

type resumedSessionKeyContextKey struct{}

func WithResumedSessionKey(ctx context.Context, key [SessionKeyLen]byte) context.Context {
	return context.WithValue(ctx, resumedSessionKeyContextKey{}, key)
}

func ResumedSessionKey(ctx context.Context) ([SessionKeyLen]byte, bool) {
	key, ok := ctx.Value(resumedSessionKeyContextKey{}).([SessionKeyLen]byte)
	return key, ok
}
