package postgres

import (
	"context"
	"errors"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

type UserNoticeRepo struct {
	tx sqlc.DBTX
}

var _ conversation.UserNoticeStore = (*UserNoticeRepo)(nil)

func NewUserNoticeRepo(tx sqlc.DBTX) *UserNoticeRepo {
	return &UserNoticeRepo{tx: tx}
}

func (r *UserNoticeRepo) LastUserNoticeShown(ctx context.Context, audience conversation.UserNoticeAudience, notice conversation.UserNotice) (conversation.UserNoticeShown, bool, error) {
	userID := uuidOrNil(audience.RouterUserID)
	if !userID.Valid {
		return conversation.UserNoticeShown{}, false, nil
	}
	row, err := dbbudget.Queries(r.tx).GetModelRouterUserNotice(ctx, sqlc.GetModelRouterUserNoticeParams{
		InstallationID: audience.InstallationID,
		RouterUserID:   uuid.UUID(userID.Bytes),
		Notice:         string(notice),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return conversation.UserNoticeShown{}, false, nil
	}
	if err != nil {
		return conversation.UserNoticeShown{}, false, err
	}
	return conversation.UserNoticeShown{Subject: row.Subject, ShownAt: row.ShownAt.Time}, true, nil
}

func (r *UserNoticeRepo) RecordUserNoticeShown(ctx context.Context, audience conversation.UserNoticeAudience, notice conversation.UserNotice, shown conversation.UserNoticeShown) error {
	userID := uuidOrNil(audience.RouterUserID)
	if !userID.Valid {
		return nil
	}
	return dbbudget.Queries(r.tx).UpsertModelRouterUserNotice(ctx, sqlc.UpsertModelRouterUserNoticeParams{
		InstallationID: audience.InstallationID,
		RouterUserID:   uuid.UUID(userID.Bytes),
		Notice:         string(notice),
		Subject:        shown.Subject,
		ShownAt:        pgtype.Timestamptz{Time: shown.ShownAt, Valid: true},
	})
}
