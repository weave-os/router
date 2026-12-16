-- name: InsertRouterServiceSettlement :exec
INSERT INTO public.router_service_settlements (
    organization_id, action_id, admitted_at, settled_at, facts
) VALUES (
    @organization_id, @action_id, @admitted_at, @settled_at, @facts
);
