-- The application database owns this table. Used only by sqlc and local tests.
CREATE TABLE public.router_service_settlements (
    organization_id varchar NOT NULL,
    action_id varchar NOT NULL,
    admitted_at timestamptz NOT NULL,
    settled_at timestamptz NOT NULL,
    facts jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (organization_id, action_id)
);
