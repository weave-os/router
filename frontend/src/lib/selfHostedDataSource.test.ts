import { isUnavailable } from "@/shared/data";

import { selfHostedDataSource } from "./selfHostedDataSource";

const fetchMock = vi.fn();

beforeEach(() => {
  fetchMock.mockResolvedValue(
    new Response(JSON.stringify({ keys: [], rows: [] }), { status: 200 }),
  );
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

function requestedURL() {
  return new URL(String(fetchMock.mock.lastCall?.[0]), "http://router.test");
}

test("requests list reads /admin/v1/metrics/details for the range", async () => {
  const { requests } = selfHostedDataSource;
  if (isUnavailable(requests)) throw new Error("requests should be available");

  await requests.list({ limit: 50, range: { from: "2026-01-01", to: "2026-01-02" } });

  const url = requestedURL();
  expect(url.pathname).toBe("/admin/v1/metrics/details");
  expect(Object.fromEntries(url.searchParams)).toEqual({
    from: "2026-01-01",
    limit: "50",
    to: "2026-01-02",
  });
});

test("API key list unwraps the response envelope", async () => {
  const { apiKeys } = selfHostedDataSource.settings;
  if (isUnavailable(apiKeys)) throw new Error("api keys should be available");

  await expect(apiKeys.list()).resolves.toEqual([]);
  expect(requestedURL().pathname).toBe("/admin/v1/keys");
});

test("capabilities without an /admin/v1 endpoint are declared unavailable", () => {
  expect(isUnavailable(selfHostedDataSource.settings.usage)).toBe(true);
});

test("individuals read /admin/v1/metrics/individuals and map activity to points", async () => {
  fetchMock.mockResolvedValue(
    new Response(
      JSON.stringify({
        individuals: [
          {
            cache_creation_tokens: 0,
            cache_read_tokens: 0,
            cost_activity: [{ time: 1, value: 2 }],
            cost_usd: 2,
            display_name: "",
            email: "ada@example.com",
            id: "ada",
            input_tokens: 10,
            last_request_at: null,
            linked: true,
            models: [],
            other_requests: 0,
            output_tokens: 5,
            passthrough_activity: [],
            passthrough_requests: 0,
            request_activity: [{ time: 1, value: 3 }],
            requests: 3,
          },
        ],
      }),
    ),
  );
  if (isUnavailable(selfHostedDataSource.individuals)) throw new Error("individuals unavailable");
  const [person] = await selfHostedDataSource.individuals.list({
    granularity: "day",
    range: { from: "2026-11-01T00:00:00Z", to: "2026-11-02T00:00:00Z" },
  });

  expect(String(fetchMock.mock.calls[0][0])).toContain("/metrics/individuals?");
  expect(person.name).toBe("ada@example.com");
  expect(person.modelMix).toBeNull();
  expect(person.usage.requestActivity).toEqual([{ x: 1, y: 3 }]);
});

test("subscription pool reads /admin/v1/subscription-pool and maps each seat", async () => {
  fetchMock.mockResolvedValue(
    new Response(
      JSON.stringify({
        enabled: true,
        seats: [
          {
            cooldown_until: null,
            display_name: "Platform seat",
            enabled: true,
            id: "seat-1",
            limit_windows: [
              { resets_at: "2026-11-05T00:00:00Z", used_fraction: 0.4, window_minutes: 10080 },
            ],
            limits_observed_at: "2026-11-04T00:00:00Z",
            owner_name: "ada@example.com",
            provider: "claude",
            served_requests: 12,
            state: "active",
          },
        ],
      }),
      { status: 200 },
    ),
  );
  const { subscriptions } = selfHostedDataSource;
  if (isUnavailable(subscriptions)) throw new Error("subscriptions should be available");

  const pool = await subscriptions.pool();

  expect(requestedURL().pathname).toBe("/admin/v1/subscription-pool");
  expect(pool.seats[0]).toMatchObject({
    displayName: "Platform seat",
    limitWindows: [{ resetsAt: "2026-11-05T00:00:00Z", usedFraction: 0.4, windowMinutes: 10080 }],
    ownerName: "ada@example.com",
    servedRequests: 12,
  });
});

test("individuals use the attribution label for an unlinked pipeline key", async () => {
  fetchMock.mockResolvedValueOnce(
    new Response(
      JSON.stringify({
        individuals: [
          {
            id: "pipeline-key",
            linked: false,
            display_name: "Build key",
            email: "",
            attribution_label: "Build pipeline",
            models: [],
            request_activity: [],
            cost_activity: [],
            passthrough_activity: [],
          },
        ],
      }),
    ),
  );
  const { individuals } = selfHostedDataSource;
  if (isUnavailable(individuals)) throw new Error("individuals unavailable");
  const [pipeline] = await individuals.list({
    granularity: "day",
    range: { from: "2026-11-01T00:00:00Z", to: "2026-11-02T00:00:00Z" },
  });
  expect(pipeline.name).toBe("Build pipeline");
  expect(pipeline.linked).toBe(false);
});
