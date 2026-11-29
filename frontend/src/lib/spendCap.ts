// API spend caps are integer USD micros. Parse decimal input without
// multiplying a floating-point dollar value, so six fractional digits round-trip.
export function parseSpendCapUsdMicros(value: string): number | undefined {
  const normalized = value.trim();
  if (normalized === "") return undefined;

  const match = /^(\d+)(?:\.(\d{1,6}))?$/.exec(normalized);
  if (!match) {
    throw new Error("Enter a non-negative USD amount with up to 6 decimal places.");
  }

  const wholeMicros = Number(match[1]) * 1_000_000;
  const fractionalMicros = Number((match[2] ?? "").padEnd(6, "0"));
  const micros = wholeMicros + fractionalMicros;
  if (!Number.isSafeInteger(micros)) {
    throw new Error("Spend cap is too large to represent safely.");
  }
  return micros;
}
