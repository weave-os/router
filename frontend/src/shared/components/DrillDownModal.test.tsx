import type { RouterDashboardDataSource } from "../data/RouterDashboardDataSource";
import type { MetricsDetailRow, MetricsDetails } from "../data/types";

import { render, screen, within } from "@testing-library/react";

import { Component, type PropsWithChildren } from "react";

import { unavailable, UnavailableReason } from "../data/availability";
import { RouterDashboardDataProvider } from "../data/RouterDashboardDataProvider";
import { DrillDownModal } from "./DrillDownModal";

class FixtureBoundary extends Component<PropsWithChildren, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  render() {
    return this.state.failed ? <p>Request panel failed to render.</p> : this.props.children;
  }
}

function row(model: string, timestamp: string): MetricsDetailRow {
  return {
    timestamp,
    request_id: model,
    requested_model: model,
    decision_model: model,
    decision_provider: "openai",
    decision_reason: "",
    sticky_hit: false,
    input_tokens: 2,
    output_tokens: 1,
    cache_creation_tokens: null,
    cache_read_tokens: null,
    requested_cost_usd: 0,
    actual_cost_usd: 0,
    total_latency_ms: 3,
    upstream_status_code: 200,
    router_user_id: "",
    client_app: "",
    turn_type: "",
    user_email: "",
  };
}

function showModal(load: () => Promise<MetricsDetails>) {
  const missing = unavailable(UnavailableReason.NotSupportedByHost, "Not used by this fixture");
  const dataSource: RouterDashboardDataSource = {
    drillDown: missing,
    individuals: missing,
    metrics: {
      costTimeseries: vi.fn(),
      modelMix: vi.fn(),
      people: vi.fn(),
      reportSummary: vi.fn(),
      series: vi.fn(),
      summary: vi.fn(),
    },
    requests: { list: load },
    settings: {
      apiKeys: missing,
      models: missing,
      providerKeys: missing,
      providers: missing,
      routing: missing,
      usage: missing,
    },
    subscriptions: missing,
  };
  render(
    <FixtureBoundary>
      <RouterDashboardDataProvider dataSource={dataSource}>
        <DrillDownModal
          fromISO="2026-12-01"
          toISO="2026-12-02"
          title="Requests"
          subtitle="Request fixture"
          open
          onOpenChange={() => {}}
        />
      </RouterDashboardDataProvider>
    </FixtureBoundary>,
    { onCaughtError: () => {} },
  );
}

test("an unreadable timestamp does not take down the request table", async () => {
  showModal(async () => ({
    rows: [row("fixture-good", "2026-12-01T12:00:00Z"), row("fixture-bad", "unreadable")],
  }));
  const table = await screen.findByRole("table");
  const validRow = within(table).getByRole("row", { name: /fixture-good/ });
  expect(validRow).toBeVisible();
  expect(within(validRow).queryByText("Unknown time")).not.toBeInTheDocument();
  const unreadableRow = within(table).getByRole("row", { name: /fixture-bad/ });
  expect(within(unreadableRow).getByText("Unknown time")).toBeVisible();
  expect(screen.queryByText("Request panel failed to render.")).toBeNull();
});

test("the request dialog displays an empty window", async () => {
  showModal(async () => ({ rows: [] }));
  expect(await screen.findByText("No requests in this window.")).toBeVisible();
  expect(screen.queryByRole("table")).toBeNull();
});

test("the request dialog displays a request failure", async () => {
  showModal(async () => {
    throw new Error("Unable to load fixture requests");
  });
  expect(await screen.findByText("Unable to load fixture requests")).toBeVisible();
  expect(screen.queryByText("No requests in this window.")).toBeNull();
});
