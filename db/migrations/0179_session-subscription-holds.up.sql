BEGIN;

CREATE TABLE router.session_subscription_holds (
  owner BYTEA NOT NULL,
  pool VARCHAR NOT NULL,
  held_until TIMESTAMPTZ NOT NULL,
  strikes INTEGER NOT NULL DEFAULT 1,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (owner, pool)
);

CREATE INDEX session_subscription_holds_held_until_idx
  ON router.session_subscription_holds (held_until);

COMMIT;
