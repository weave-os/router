import { describe, expect, it, vi } from "vitest";

import { drillDownRange } from "./drillDown";
import { RouterMetricType } from "./metricSeries";

const RANGE = { from: "2026-10-01T00:00:00.000Z", to: "2026-10-10T12:00:00.000Z" };
const BASE = { granularity: "day" as const, range: RANGE, type: RouterMetricType.Cost };

describe("drillDownRange", () => {
  it("keeps the chart range for totals", () => {
    expect(drillDownRange({ ...BASE, granularity: null })).toEqual(RANGE);
  });

  it("narrows to the clicked bucket", () => {
    expect(
      drillDownRange({ ...BASE, bucketStart: Date.parse("2026-10-03T00:00:00.000Z") }),
    ).toEqual({
      from: "2026-10-03T00:00:00.000Z",
      to: "2026-10-04T00:00:00.000Z",
    });
  });

  it.each([
    ["hour", "2026-03-08T06:00:00.000Z", "2026-03-08T07:00:00.000Z"],
    ["day", "2026-03-08T00:00:00.000Z", "2026-03-09T00:00:00.000Z"],
    ["week", "2026-10-26T00:00:00.000Z", "2026-11-02T00:00:00.000Z"],
  ] as const)("keeps %s buckets in UTC across a local clock change", (granularity, from, to) => {
    vi.stubEnv("TZ", "America/New_York");
    try {
      const bucketStart = Date.parse(from);
      expect(new Date(bucketStart).getTimezoneOffset()).not.toBe(new Date(to).getTimezoneOffset());
      expect(
        drillDownRange({
          ...BASE,
          bucketStart,
          granularity,
          range: { from: "2026-01-01T00:00:00.000Z", to: "2026-12-31T00:00:00.000Z" },
        }),
      ).toEqual({ from, to });
    } finally {
      vi.unstubAllEnvs();
    }
  });

  it("clips the bucket to the chart range", () => {
    expect(
      drillDownRange({ ...BASE, bucketStart: Date.parse("2026-10-10T00:00:00.000Z") }).to,
    ).toBe(RANGE.to);
  });

  it("keeps the range start for cumulative charts", () => {
    expect(
      drillDownRange({
        ...BASE,
        bucketStart: Date.parse("2026-10-03T00:00:00.000Z"),
        cumulative: true,
      }),
    ).toEqual({ from: RANGE.from, to: "2026-10-04T00:00:00.000Z" });
  });
});
