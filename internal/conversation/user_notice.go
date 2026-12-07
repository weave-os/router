package conversation

import (
	"context"
	"time"

	"weave-os/router/internal/observability"

	"github.com/google/uuid"
)

type UserNotice string

const (
	UserNoticePickedModel         UserNotice = "picked_model"
	UserNoticeCodexPlanSpent      UserNotice = "codex_plan_spent"
	UserNoticeCodexLoginRejected  UserNotice = "codex_login_rejected"
	UserNoticeClaudePlanSpent     UserNotice = "claude_plan_spent"
	UserNoticeClaudeLoginRejected UserNotice = "claude_login_rejected"
)

const pickedModelNoticeQuietPeriod = 30 * 24 * time.Hour

const reconnectNudgeQuietPeriod = 24 * time.Hour

func (n UserNotice) QuietPeriod() time.Duration {
	if n == UserNoticePickedModel {
		return pickedModelNoticeQuietPeriod
	}
	return reconnectNudgeQuietPeriod
}

type UserNoticeAudience struct {
	InstallationID uuid.UUID
	RouterUserID   string
}

type UserNoticeShown struct {
	Subject string
	ShownAt time.Time
}

type UserNoticeStore interface {
	LastUserNoticeShown(ctx context.Context, audience UserNoticeAudience, notice UserNotice) (UserNoticeShown, bool, error)
	RecordUserNoticeShown(ctx context.Context, audience UserNoticeAudience, notice UserNotice, shown UserNoticeShown) error
}

type UserNoticeLedger struct {
	Store UserNoticeStore
	Now   func() time.Time
}

func (l UserNoticeLedger) RecentlyShown(ctx context.Context, audience UserNoticeAudience, notice UserNotice, subject string) bool {
	if !l.tracks(audience) {
		return false
	}
	shown, found, err := l.Store.LastUserNoticeShown(ctx, audience, notice)
	if err != nil {
		observability.FromContext(ctx).Warn("User notice lookup failed; falling back to history echo", "notice", string(notice), "err", err)
		return false
	}
	return found && shown.Subject == subject && l.Now().Sub(shown.ShownAt) < notice.QuietPeriod()
}

func (l UserNoticeLedger) RecordShown(ctx context.Context, audience UserNoticeAudience, notice UserNotice, subject string) {
	if !l.tracks(audience) {
		return
	}
	if err := l.Store.RecordUserNoticeShown(context.WithoutCancel(ctx), audience, notice, UserNoticeShown{Subject: subject, ShownAt: l.Now()}); err != nil {
		observability.FromContext(ctx).Warn("User notice record failed", "notice", string(notice), "err", err)
	}
}

func (l UserNoticeLedger) tracks(audience UserNoticeAudience) bool {
	return l.Store != nil && l.Now != nil && audience.InstallationID != uuid.Nil && audience.RouterUserID != ""
}
