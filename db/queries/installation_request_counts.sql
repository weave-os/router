-- Adds a replica's batched request count to an installation's current minute
-- window and returns the shared totals for that window and the one before it,
-- which the limiter combines into a sliding-window estimate. A zero count
-- still refreshes the totals.
-- name: AddInstallationRequestWindowCount :one
WITH bumped AS (
    INSERT INTO router.installation_request_windows (installation_id, surface, window_start, request_count)
    VALUES (@installation_id::uuid, @surface::text, @window_start::timestamptz, @request_count::bigint)
    ON CONFLICT (installation_id, surface, window_start) DO UPDATE
    SET request_count = router.installation_request_windows.request_count + EXCLUDED.request_count
    RETURNING request_count
)
SELECT
    bumped.request_count::bigint AS current_count,
    COALESCE((
        SELECT previous.request_count
        FROM router.installation_request_windows AS previous
        WHERE previous.installation_id = @installation_id::uuid
          AND previous.surface = @surface::text
          AND previous.window_start = @previous_window_start::timestamptz
    ), 0)::bigint AS previous_count
FROM bumped;

-- Deletes request windows that no sliding-window estimate reads any more.
-- name: DeleteInstallationRequestWindowsBefore :execrows
DELETE FROM router.installation_request_windows
WHERE window_start < @cutoff::timestamptz;
