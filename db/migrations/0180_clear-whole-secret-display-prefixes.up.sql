-- Display parts used to keep a secret of 12 characters or fewer whole as the
-- prefix, with an empty suffix (NULL in telemetry). Every longer secret got a
-- 4-character suffix, so a prefix without a suffix is exactly such a secret.
-- Clear it to what is written for short secrets now.
--
-- The telemetry UPDATE scans the table without an index, but takes only ROW
-- EXCLUSIVE, so inserts and reads continue; the application never updates
-- telemetry rows. Both statements are re-runnable.
BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '15min';

UPDATE router.model_router_external_api_keys
    SET key_prefix = ''
    WHERE key_prefix <> '' AND key_suffix = '';

UPDATE router.model_router_request_telemetry
    SET credential_key_prefix = NULL
    WHERE credential_key_prefix IS NOT NULL AND credential_key_suffix IS NULL;

COMMIT;
