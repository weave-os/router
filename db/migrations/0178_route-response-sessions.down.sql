BEGIN;

ALTER TABLE router.route_decisions DROP COLUMN response_scope;

DROP TABLE router.route_response_sessions;

COMMIT;
