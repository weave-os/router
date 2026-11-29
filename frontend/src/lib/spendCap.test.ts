import { parseSpendCapUsdMicros } from "./spendCap";

test.each<[string, number]>([
  ["50", 50_000_000],
  ["0", 0],
  ["1.2", 1_200_000],
  ["0.123456", 123_456],
  [" 0001.010 ", 1_010_000],
])("parses %s USD into integer micros", (input, expected) => {
  expect(parseSpendCapUsdMicros(input)).toBe(expected);
});

test.each<string>(["", "   "])("leaves a blank cap uncapped", input => {
  expect(parseSpendCapUsdMicros(input)).toBeUndefined();
});

test.each<string>(["-1", ".5", "1.", "1e2", "1.1234567", "$50"])(
  "rejects invalid spend-cap input %s",
  input => {
    expect(() => parseSpendCapUsdMicros(input)).toThrow();
  },
);

test("rejects values that exceed JavaScript's exact integer range", () => {
  expect(() => parseSpendCapUsdMicros("9007199254.75")).toThrow(
    "Spend cap is too large to represent safely.",
  );
});
