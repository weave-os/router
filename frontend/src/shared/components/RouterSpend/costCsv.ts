export interface CostBucket {
  actual: number;
  /** Null when the comparison model couldn't be priced, which is different from a $0 comparison. */
  comparison: number | null;
  time: number;
}

function revokeCostCsvUrl(url: string) {
  try {
    URL.revokeObjectURL(url);
  } catch (error) {
    console.error("Failed to revoke cost CSV object URL", url, error);
  }
}

// Keep sub-microdollar amounts in decimal form without rounding to cents.
const usd = new Intl.NumberFormat("en-US", {
  maximumSignificantDigits: 21,
  useGrouping: false,
});

export function downloadCostCsv(buckets: readonly CostBucket[]) {
  const rows = buckets.map(({ time, actual, comparison }) =>
    [
      new Date(time).toISOString(),
      usd.format(actual),
      comparison == null ? "" : usd.format(comparison),
    ].join(","),
  );
  const csv = ["bucket_start_utc,catalog_usd,comparison_usd", ...rows, ""].join("\r\n");
  const url = URL.createObjectURL(new Blob([csv], { type: "text/csv;charset=utf-8" }));
  try {
    const link = document.createElement("a");
    link.href = url;
    link.download = "router-costs.csv";
    link.click();
  } finally {
    try {
      setTimeout(() => revokeCostCsvUrl(url), 1000);
    } catch (error) {
      console.error("Failed to schedule cost CSV object URL revocation", url, error);
      revokeCostCsvUrl(url);
    }
  }
}
