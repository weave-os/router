import type {
  RouterDashboardDataSource,
  RouterMetricPoint,
  RouterMetricSeries,
  RouterReportSummary,
} from "../../data";

import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import {
  RouterCostType,
  RouterDashboardDataProvider,
  unavailable,
  UnavailableReason,
} from "../../data";
import { LoadState } from "../../tools/LoadState";
import { Chart } from "../Chart";
import { TooltipProvider } from "../molecules/Tooltip";
import { downloadCostCsv } from "./costCsv";
import { costBuckets, RouterCostBreakdownChart } from "./RouterSpendCharts";

vi.mock("../Chart", async importOriginal => ({
  ...(await importOriginal<typeof import("../Chart")>()),
  Chart: vi.fn(() => null),
}));

const RANGE = { from: "2026-01-01T00:00:00.000Z", to: "2026-01-03T00:00:00.000Z" };

const REPORT_SUMMARY: RouterReportSummary = {
  comparisonCostUSD: 1.5,
  comparisonModel: "openai/gpt-5",
  lastRequestAt: "2026-01-02T00:00:00.000Z",
  requestCount: 10,
  savingsUSD: 0.5,
  totalCostUSD: 1,
  totalTokens: 1000,
};

function readBlob(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result));
    reader.onerror = () => reject(reader.error ?? new Error("Failed to read blob"));
    reader.readAsText(blob);
  });
}

function stubDownloadEnvironment() {
  let nextId = 0;
  const create = vi.fn((_blob: Blob) => `blob:costs-${++nextId}`);
  const revoke = vi.fn();
  vi.stubGlobal(
    "URL",
    class extends URL {
      static createObjectURL = create;
      static revokeObjectURL = revoke;
    },
  );
  const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
  return { click, create, revoke };
}

function dataSourceWith(
  series: RouterDashboardDataSource["metrics"]["series"],
  reportSummary: RouterDashboardDataSource["metrics"]["reportSummary"] = vi
    .fn()
    .mockResolvedValue(REPORT_SUMMARY),
): RouterDashboardDataSource {
  const notSupported = unavailable(UnavailableReason.NotSupportedByHost, "n/a");
  return {
    drillDown: notSupported,
    individuals: notSupported,
    metrics: {
      costTimeseries: vi.fn(),
      modelMix: vi.fn(),
      people: vi.fn(),
      reportSummary,
      series,
      summary: vi.fn(),
    },
    requests: notSupported,
    settings: {
      apiKeys: notSupported,
      models: notSupported,
      providerKeys: notSupported,
      providers: notSupported,
      routing: notSupported,
      usage: notSupported,
    },
    subscriptions: notSupported,
  };
}

function renderCostChart(dataSource: RouterDashboardDataSource) {
  return render(
    <TooltipProvider>
      <RouterDashboardDataProvider dataSource={dataSource}>
        <RouterCostBreakdownChart granularity="day" range={RANGE} />
      </RouterDashboardDataProvider>
    </TooltipProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  vi.clearAllMocks();
});

describe("downloadCostCsv", () => {
  it("downloads UTC buckets in order and keeps missing comparisons distinct from zero", async () => {
    const { click, create, revoke } = stubDownloadEnvironment();
    vi.useFakeTimers();

    downloadCostCsv(
      costBuckets([
        { group: RouterCostType.Actual, time: 1000, value: 0.000123 },
        { group: RouterCostType.Comparison, time: 0, value: 0 },
        { group: RouterCostType.Actual, time: 0, value: 2 },
      ]),
    );

    expect(click).toHaveBeenCalledOnce();
    expect(click.mock.contexts[0]).toMatchObject({
      download: "router-costs.csv",
      href: "blob:costs-1",
    });
    vi.runAllTimers();
    expect(revoke).toHaveBeenCalledWith("blob:costs-1");

    vi.useRealTimers();
    expect(await readBlob(create.mock.calls[0][0])).toBe(
      "bucket_start_utc,catalog_usd,comparison_usd\r\n1970-01-01T00:00:00.000Z,2,0\r\n1970-01-01T00:00:01.000Z,0.000123,\r\n",
    );
  });

  it("revokes the captured object URL even when link.click throws", () => {
    const { click, revoke } = stubDownloadEnvironment();
    click.mockImplementation(function clickThatMutatesAndThrows(this: HTMLAnchorElement) {
      this.href = "https://example.invalid/changed";
      throw new Error("click failed");
    });
    vi.useFakeTimers();

    expect(() => downloadCostCsv([{ actual: 1, comparison: 2, time: 0 }])).toThrow("click failed");
    vi.runAllTimers();
    expect(revoke).toHaveBeenCalledWith("blob:costs-1");
  });

  it("reports revokeObjectURL failures with the object URL instead of throwing unhandled", () => {
    const { revoke } = stubDownloadEnvironment();
    const revokeError = new Error("revoke failed");
    revoke.mockImplementation(() => {
      throw revokeError;
    });
    const errorSpy = vi.spyOn(console, "error").mockImplementation(() => {});
    vi.useFakeTimers();

    downloadCostCsv([{ actual: 1, comparison: 2, time: 0 }]);
    expect(() => vi.runAllTimers()).not.toThrow();
    expect(errorSpy).toHaveBeenCalledWith(
      "Failed to revoke cost CSV object URL",
      "blob:costs-1",
      revokeError,
    );
  });
});

describe("RouterCostBreakdownChart CSV menu", () => {
  const SYNTHETIC_POINTS: readonly RouterMetricPoint[] = [
    { group: RouterCostType.Actual, time: Date.UTC(2026, 0, 2, 0, 0, 0), value: 0.000123 },
    { group: RouterCostType.Comparison, time: Date.UTC(2026, 0, 1, 0, 0, 0), value: 0 },
    { group: RouterCostType.Actual, time: Date.UTC(2026, 0, 1, 0, 0, 0), value: 2 },
    { group: RouterCostType.Actual, time: Date.UTC(2026, 0, 1, 12, 0, 0), value: 0.123456 },
    { group: RouterCostType.Comparison, time: Date.UTC(2026, 0, 1, 12, 0, 0), value: 1.5 },
  ];

  const EXPECTED_CSV = [
    "bucket_start_utc,catalog_usd,comparison_usd",
    "2026-01-01T00:00:00.000Z,2,0",
    "2026-01-01T12:00:00.000Z,0.123456,1.5",
    "2026-01-02T00:00:00.000Z,0.000123,",
    "",
  ].join("\r\n");

  it("exports identical CSV from the ChartCard menu in Breakdown and Trend modes", async () => {
    const user = userEvent.setup();
    const { click, create, revoke } = stubDownloadEnvironment();
    renderCostChart(dataSourceWith(vi.fn().mockResolvedValue({ values: SYNTHETIC_POINTS })));

    await user.click(screen.getByRole("button", { name: "Chart options" }));
    const breakdownDownload = await screen.findByRole("button", { name: /Download costs as CSV/i });

    vi.useFakeTimers();
    fireEvent.click(breakdownDownload);
    act(() => {
      vi.runAllTimers();
    });
    vi.useRealTimers();

    expect(click).toHaveBeenCalledTimes(1);
    expect(click.mock.contexts[0]).toMatchObject({
      download: "router-costs.csv",
      href: "blob:costs-1",
    });
    expect(revoke).toHaveBeenCalledWith("blob:costs-1");
    const breakdownCsv = await readBlob(create.mock.calls[0][0]);
    expect(breakdownCsv).toBe(EXPECTED_CSV);

    // Close the chart options popover and switch from Breakdown to Trend mode.
    await user.click(screen.getByRole("button", { name: "Chart options" }));
    await user.click(screen.getByRole("button", { name: "Breakdown" }));
    await user.click(screen.getByRole("button", { name: "Trend" }));
    expect(screen.getByRole("button", { name: "Trend" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Chart options" }));
    const trendDownload = await screen.findByRole("button", { name: /Download costs as CSV/i });

    vi.useFakeTimers();
    fireEvent.click(trendDownload);
    act(() => {
      vi.runAllTimers();
    });
    vi.useRealTimers();

    expect(click).toHaveBeenCalledTimes(2);
    expect(click.mock.contexts[1]).toMatchObject({
      download: "router-costs.csv",
      href: "blob:costs-2",
    });
    expect(revoke).toHaveBeenCalledWith("blob:costs-2");
    const trendCsv = await readBlob(create.mock.calls[1][0]);
    expect(trendCsv).toBe(breakdownCsv);
  });

  it("exports raw buckets when the comparison baseline is absent for the entire range", async () => {
    const user = userEvent.setup();
    const { create, revoke } = stubDownloadEnvironment();
    const unpricedPoints: readonly RouterMetricPoint[] = [
      { group: RouterCostType.Actual, time: Date.UTC(2026, 0, 1, 0, 0, 0), value: 0 },
      { group: RouterCostType.Actual, time: Date.UTC(2026, 0, 2, 0, 0, 0), value: 0.00456 },
    ];
    renderCostChart(dataSourceWith(vi.fn().mockResolvedValue({ values: unpricedPoints })));

    await user.click(screen.getByRole("button", { name: "Chart options" }));
    const downloadButton = await screen.findByRole("button", { name: /Download costs as CSV/i });

    vi.useFakeTimers();
    fireEvent.click(downloadButton);
    act(() => {
      vi.runAllTimers();
    });
    vi.useRealTimers();

    expect(revoke).toHaveBeenCalledWith("blob:costs-1");
    expect(await readBlob(create.mock.calls[0][0])).toBe(
      "bucket_start_utc,catalog_usd,comparison_usd\r\n2026-01-01T00:00:00.000Z,0,\r\n2026-01-02T00:00:00.000Z,0.00456,\r\n",
    );
  });

  it("omits the CSV download item in the empty state", async () => {
    const user = userEvent.setup();
    const series = vi.fn().mockResolvedValue({ values: [] });
    renderCostChart(dataSourceWith(series));

    await waitFor(() =>
      expect(vi.mocked(Chart).mock.calls.some(([props]) => LoadState.isLoaded(props.data))).toBe(
        true,
      ),
    );
    await user.click(screen.getByRole("button", { name: "Chart options" }));

    expect(await screen.findByRole("button", { name: /Copy link to chart/i })).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /Download costs as CSV/i }),
    ).not.toBeInTheDocument();
  });

  it("omits the CSV download item in the loading state", async () => {
    const user = userEvent.setup();
    const pendingSeries = vi.fn(() => new Promise<RouterMetricSeries>(() => {}));
    renderCostChart(dataSourceWith(pendingSeries));

    await waitFor(() =>
      expect(vi.mocked(Chart).mock.calls.some(([props]) => LoadState.isLoading(props.data))).toBe(
        true,
      ),
    );
    await user.click(screen.getByRole("button", { name: "Chart options" }));

    expect(await screen.findByRole("button", { name: /Copy link to chart/i })).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /Download costs as CSV/i }),
    ).not.toBeInTheDocument();
  });
});
