-- name: GetModelRouterUserNotice :one
SELECT subject, shown_at
FROM router.model_router_user_notices
WHERE installation_id = @installation_id::uuid
  AND router_user_id = @router_user_id::uuid
  AND notice = @notice::text;

-- name: UpsertModelRouterUserNotice :exec
INSERT INTO router.model_router_user_notices (installation_id, router_user_id, notice, subject, shown_at)
VALUES (@installation_id::uuid, @router_user_id::uuid, @notice::text, @subject::text, @shown_at::timestamptz)
ON CONFLICT (installation_id, router_user_id, notice)
DO UPDATE SET subject = EXCLUDED.subject, shown_at = EXCLUDED.shown_at;
