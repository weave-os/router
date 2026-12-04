BEGIN;

-- Last time each router user was shown a once-per-user terminal notice (the
-- picked-model "not routing" notice, the subscription reconnect nudges). The
-- router reads it before showing a notice whose text is no longer in the
-- client's history, so a compaction or a new session does not repeat it.
-- subject is what the notice was about (the picked model; '' for nudges): a
-- different subject shows the notice again.
CREATE TABLE router.model_router_user_notices (
  installation_id UUID NOT NULL REFERENCES router.model_router_installations(id) ON DELETE CASCADE,
  router_user_id UUID NOT NULL,
  notice TEXT NOT NULL,
  subject TEXT NOT NULL DEFAULT '',
  shown_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (installation_id, router_user_id, notice)
);

COMMIT;
