import { type RouterIndividual, RouterRoutingState } from "../../data";
import { buildRouterIndividualRows, cacheReadShare } from "./buildRouterIndividualRows";
import { RouterIndividualRowKind, type RouterIndividualUsage } from "./types";

function makeIndividual(id: string, usage: Partial<RouterIndividualUsage>): RouterIndividual {
  return {
    avatarUrl: null,
    email: null,
    id,
    lastRequestAt: null,
    linked: true,
    modelMix: null,
    name: id,
    usage: {
      cacheCreationTokens: 0,
      cacheReadTokens: 0,
      cost: 0,
      costActivity: [],
      inputTokens: 0,
      promptTokens: 0,
      outputTokens: 0,
      passthroughRequestActivity: [],
      passthroughRequests: 0,
      requestActivity: [],
      requests: 0,
      ...usage,
    },
  };
}

describe("cacheReadShare", () => {
  it("does not add cache reads to an already inclusive prompt", () => {
    const usage = {
      inputTokens: 100,
      cacheReadTokens: 60,
      cacheCreationTokens: 0,
      promptTokens: 100,
    };
    expect(cacheReadShare(usage)).toBe(0.6);
  });

  it("includes cache writes in input and excludes output", () => {
    const usage = {
      inputTokens: 30,
      promptTokens: 100,
      cacheReadTokens: 60,
      cacheCreationTokens: 10,
      outputTokens: 900,
    };
    expect(cacheReadShare(usage)).toBe(0.6);
  });

  it("distinguishes zero reuse from no input", () => {
    const empty = { promptTokens: 0, cacheReadTokens: 0 };
    expect(cacheReadShare(empty)).toBeNull();
    expect(cacheReadShare({ cacheReadTokens: 10 })).toBeNull();
    expect(cacheReadShare({ ...empty, promptTokens: 10 })).toBe(0);
    expect(cacheReadShare({ promptTokens: 10, cacheReadTokens: 10 })).toBe(1);
  });

  it("computes group row share from summed token totals across unequal row sizes", () => {
    // Individual shares are 600 / 800 = 0.75 and 0 / 200 = 0 (unweighted mean 0.375).
    // Summed input totals are 300 uncached + 600 read + 100 write = 1000 (weighted share 0.6).
    const rows = buildRouterIndividualRows(
      [
        makeIndividual("routed-large", {
          inputTokens: 200,
          promptTokens: 800,
          cacheReadTokens: 600,
          cacheCreationTokens: 0,
          outputTokens: 500,
          requests: 10,
        }),
        makeIndividual("routed-small", {
          inputTokens: 100,
          promptTokens: 200,
          cacheReadTokens: 0,
          cacheCreationTokens: 100,
          outputTokens: 50,
          requests: 2,
        }),
        makeIndividual("passthrough-member", {
          requests: 2,
          passthroughRequests: 2,
        }),
      ],
      "",
    );

    const routedGroup = rows.find(
      row => row.kind === RouterIndividualRowKind.Group && row.group === RouterRoutingState.Routed,
    );
    expect(routedGroup).toBeDefined();
    expect(cacheReadShare(routedGroup!.usage)).toBe(0.6);

    const passthroughGroup = rows.find(
      row =>
        row.kind === RouterIndividualRowKind.Group && row.group === RouterRoutingState.Passthrough,
    );
    expect(passthroughGroup).toBeDefined();
    expect(cacheReadShare(passthroughGroup!.usage)).toBeNull();
  });
});
