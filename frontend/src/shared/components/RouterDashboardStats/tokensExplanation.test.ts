import { tokensExplanation } from "./RouterDashboardStats";

describe("tokensExplanation", () => {
  it("says the total leaves out cache tokens and shows them when the server sends them", () => {
    const text = tokensExplanation({ cacheCreationTokens: 24, cacheReadTokens: 400 });

    expect(text).toContain("Cache reads and writes are not included");
    expect(text).toContain("400 cache read");
    expect(text).toContain("24 cache write");
    expect(text).toContain("Individuals page include all four");
  });

  it("still explains the total when an older server sends no cache totals", () => {
    const text = tokensExplanation({});

    expect(text).toContain("Cache reads and writes are not included");
    expect(text).not.toContain("cache read,");
  });
});
