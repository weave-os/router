package analytics

import (
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

var ErrOrgSpendCursorInvalid = errors.New("malformed org spend decision cursor")

const (
	orgSpendCursorVersion   = "v1"
	orgSpendCursorSeparator = "|"
)

type OrgSpendDecisionCursor struct {
	RecordedAt time.Time
	ID         string
}

func (c OrgSpendDecisionCursor) IsZero() bool { return c.RecordedAt.IsZero() && c.ID == "" }

func (c OrgSpendDecisionCursor) String() string {
	if c.IsZero() {
		return ""
	}
	token := strings.Join([]string{
		orgSpendCursorVersion,
		c.RecordedAt.UTC().Format(time.RFC3339Nano),
		c.ID,
	}, orgSpendCursorSeparator)
	return base64.RawURLEncoding.EncodeToString([]byte(token))
}

func ParseOrgSpendDecisionCursor(token string) (OrgSpendDecisionCursor, error) {
	if token == "" {
		return OrgSpendDecisionCursor{}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return OrgSpendDecisionCursor{}, ErrOrgSpendCursorInvalid
	}
	parts := strings.Split(string(raw), orgSpendCursorSeparator)
	if len(parts) != 3 || parts[0] != orgSpendCursorVersion || parts[2] == "" {
		return OrgSpendDecisionCursor{}, ErrOrgSpendCursorInvalid
	}
	recordedAt, err := time.Parse(time.RFC3339Nano, parts[1])
	if err != nil {
		return OrgSpendDecisionCursor{}, ErrOrgSpendCursorInvalid
	}
	if err := validateCursorID(parts[2]); err != nil {
		return OrgSpendDecisionCursor{}, err
	}
	return OrgSpendDecisionCursor{RecordedAt: recordedAt.UTC(), ID: parts[2]}, nil
}

func validateCursorID(id string) error {
	if _, err := uuid.Parse(id); err != nil {
		return ErrOrgSpendCursorInvalid
	}
	return nil
}
