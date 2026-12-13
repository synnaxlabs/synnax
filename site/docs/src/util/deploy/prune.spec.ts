// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, type Mock, vi } from "vitest";

import {
  createVercel,
  type Deployment,
  MAX_WAIT,
  MAX_WAITS,
  prune,
  RateLimitError,
  RECHECK_EVERY,
  type Vercel,
} from "@/util/deploy/prune";

const DAY = 24 * 60 * 60 * 1000;
const NOW = 100 * DAY;
const OPTIONS = { now: NOW, keep: 7 * DAY, limit: 200 };

const json = (
  body: unknown,
  status = 200,
  headers: Record<string, string> = {},
): Response => new Response(JSON.stringify(body), { status, headers });

// Each call answers with the next response.
const responses = (...answers: Response[]): Mock<typeof globalThis.fetch> => {
  const fetch = vi.fn<typeof globalThis.fetch>();
  answers.forEach((answer) => fetch.mockResolvedValueOnce(answer));
  return fetch;
};

// Each read of what the domains serve answers with the next set, then the last one.
const fake = (deployments: Deployment[], ...served: string[][]) => {
  const removed: string[] = [];
  let reads = 0;
  const vercel: Vercel = {
    deployments: async () => deployments,
    served: async () => new Set(served[Math.min(reads++, served.length - 1)] ?? []),
    remove: async (id) => {
      removed.push(id);
    },
  };
  return { vercel, removed, reads: () => reads };
};

const daysAgo = (
  id: string,
  days: number,
  version: string | null = "next",
): Deployment => ({
  id,
  created: NOW - days * DAY,
  version,
});

describe("prune", () => {
  it("should remove an old deployment that no domain serves", async () => {
    const { vercel, removed } = fake([daysAgo("old", 9), daysAgo("newer", 8)]);
    expect(await prune(vercel, OPTIONS)).toEqual(["old"]);
    expect(removed).toEqual(["old"]);
  });

  it("should keep a deployment that a domain serves, however old", async () => {
    const { vercel, removed } = fake(
      [daysAgo("v0-60", 400, "0.60"), daysAgo("older", 500, "0.60")],
      ["v0-60"],
    );
    expect(await prune(vercel, OPTIONS)).toEqual([]);
    expect(removed).toEqual([]);
  });

  it("should keep the newest unserved deployment of each version", async () => {
    const { vercel } = fake(
      [
        daysAgo("live61", 20, "0.61"),
        daysAgo("back61", 30, "0.61"),
        daysAgo("old61", 40, "0.61"),
        daysAgo("back60", 50, "0.60"),
      ],
      ["live61"],
    );
    expect(await prune(vercel, OPTIONS)).toEqual(["old61"]);
  });

  it("should keep a deployment younger than keep", async () => {
    const { vercel, removed } = fake([daysAgo("new", 6), daysAgo("newer", 5)]);
    expect(await prune(vercel, OPTIONS)).toEqual([]);
    expect(removed).toEqual([]);
  });

  it("should remove the oldest deployments first, up to the limit", async () => {
    const { vercel, removed } = fake([
      daysAgo("b", 9),
      daysAgo("c", 8),
      daysAgo("a", 10),
      daysAgo("newest", 1),
    ]);
    expect(await prune(vercel, { ...OPTIONS, limit: 2 })).toEqual(["a", "b"]);
    expect(removed).toEqual(["a", "b"]);
  });

  it("should keep a deployment that a domain starts to serve during the run", async () => {
    const stale = Array.from({ length: RECHECK_EVERY + 2 }, (_, i) =>
      daysAgo(`d${i}`, 100 - i),
    );
    const target = stale[RECHECK_EVERY].id;
    const { vercel, removed, reads } = fake(
      [...stale, daysAgo("newest", 1)],
      [],
      [target],
    );
    const result = await prune(vercel, OPTIONS);
    expect(reads()).toEqual(2);
    expect(result).not.toContain(target);
    expect(removed).toHaveLength(RECHECK_EVERY + 1);
  });

  it("should stop and return what it removed when the rate limit stops it", async () => {
    const { vercel, removed } = fake([
      daysAgo("a", 12),
      daysAgo("b", 11),
      daysAgo("c", 10),
      daysAgo("newest", 1),
    ]);
    const remove = vercel.remove;
    vercel.remove = async (id) => {
      if (id === "b") throw new RateLimitError("DELETE", `/v13/deployments/${id}`);
      await remove(id);
    };
    expect(await prune(vercel, OPTIONS)).toEqual(["a"]);
    expect(removed).toEqual(["a"]);
  });

  it("should throw when a removal fails for another reason", async () => {
    const { vercel } = fake([daysAgo("old", 9), daysAgo("newer", 8)]);
    vercel.remove = async () => {
      throw new Error("Vercel returned 500");
    };
    await expect(prune(vercel, OPTIONS)).rejects.toThrow("Vercel returned 500");
  });

  it("should remove nothing when it cannot read what the domains serve", async () => {
    const { vercel, removed } = fake([daysAgo("old", 9), daysAgo("newer", 8)]);
    vercel.served = async () => {
      throw new Error("Vercel returned 500");
    };
    await expect(prune(vercel, OPTIONS)).rejects.toThrow("Vercel returned 500");
    expect(removed).toEqual([]);
  });
});

describe("createVercel", () => {
  const options = { token: "secret", team: "team_1", project: "prj_1" };

  describe("deployments", () => {
    it("should read every page of production deployments", async () => {
      const fetch = responses(
        json({
          deployments: [{ uid: "dpl_2", created: 2, meta: { docsVersion: "0.62" } }],
          pagination: { next: 2 },
        }),
        json({
          deployments: [{ uid: "dpl_1", created: 1, meta: {} }],
          pagination: { next: null },
        }),
      );
      const vercel = createVercel({ ...options, fetch });
      expect(await vercel.deployments()).toEqual([
        { id: "dpl_2", created: 2, version: "0.62" },
        { id: "dpl_1", created: 1, version: null },
      ]);
      expect(fetch.mock.calls.map(([url]) => url)).toEqual([
        "https://api.vercel.com/v6/deployments?projectId=prj_1&target=production" +
          "&state=READY&limit=100&teamId=team_1",
        "https://api.vercel.com/v6/deployments?projectId=prj_1&target=production" +
          "&state=READY&limit=100&until=2&teamId=team_1",
      ]);
      expect(new Headers(fetch.mock.calls[0][1]?.headers).get("Authorization")).toEqual(
        "Bearer secret",
      );
    });

    it("should throw when Vercel fails", async () => {
      const vercel = createVercel({ ...options, fetch: responses(json({}, 500)) });
      await expect(vercel.deployments()).rejects.toThrow("Vercel returned 500");
    });
  });

  describe("served", () => {
    it("should read the deployment that each domain serves", async () => {
      const fetch = responses(
        json({ domains: [{ name: "docs.synnaxlabs.com" }], pagination: { next: 5 } }),
        json({ domains: [{ name: "next.docs.synnaxlabs.com" }], pagination: null }),
        json({ deploymentId: "dpl_root" }),
        json({ deploymentId: "dpl_next" }),
      );
      const vercel = createVercel({ ...options, fetch });
      expect(await vercel.served()).toEqual(new Set(["dpl_root", "dpl_next"]));
      expect(fetch.mock.calls.map(([url]) => url)).toEqual([
        "https://api.vercel.com/v9/projects/prj_1/domains?limit=100&teamId=team_1",
        "https://api.vercel.com/v9/projects/prj_1/domains?limit=100&until=5&teamId=team_1",
        "https://api.vercel.com/v4/aliases/docs.synnaxlabs.com?teamId=team_1",
        "https://api.vercel.com/v4/aliases/next.docs.synnaxlabs.com?teamId=team_1",
      ]);
    });

    it("should skip a domain that serves nothing yet", async () => {
      const fetch = responses(
        json({ domains: [{ name: "v0-63.docs.synnaxlabs.com" }, { name: "docs.x" }] }),
        json({}, 404),
        json({ deploymentId: "dpl_root" }),
      );
      const vercel = createVercel({ ...options, fetch });
      expect(await vercel.served()).toEqual(new Set(["dpl_root"]));
    });

    it("should skip an alias that points to no deployment", async () => {
      const fetch = responses(
        json({ domains: [{ name: "v0-63.docs.synnaxlabs.com" }, { name: "docs.x" }] }),
        json({ deploymentId: null }),
        json({ deploymentId: "dpl_root" }),
      );
      const vercel = createVercel({ ...options, fetch });
      expect(await vercel.served()).toEqual(new Set(["dpl_root"]));
    });

    it("should throw when an alias lookup fails", async () => {
      const fetch = responses(json({ domains: [{ name: "docs.x" }] }), json({}, 500));
      const vercel = createVercel({ ...options, fetch });
      await expect(vercel.served()).rejects.toThrow(
        "Vercel returned 500 for GET /v4/aliases/docs.x",
      );
    });

    it("should throw when the project has no domains", async () => {
      const vercel = createVercel({
        ...options,
        fetch: responses(json({ domains: [] })),
      });
      await expect(vercel.served()).rejects.toThrow("Project prj_1 has no domains");
    });
  });

  describe("remove", () => {
    it("should delete the deployment", async () => {
      const fetch = responses(json({ state: "DELETED" }));
      await createVercel({ ...options, fetch }).remove("dpl_1");
      expect(fetch.mock.calls[0][0]).toEqual(
        "https://api.vercel.com/v13/deployments/dpl_1?teamId=team_1",
      );
      expect(fetch.mock.calls[0][1]?.method).toEqual("DELETE");
    });

    const limited = (headers: Record<string, string>): Response =>
      json({}, 429, headers);

    it("should wait for Retry-After and try again", async () => {
      const fetch = responses(limited({ "Retry-After": "2" }), json({}));
      const sleep = vi.fn(async () => {});
      await createVercel({ ...options, fetch, sleep }).remove("dpl_1");
      expect(sleep.mock.calls).toEqual([[2000]]);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("should wait until X-RateLimit-Reset and try again", async () => {
      const fetch = responses(limited({ "X-RateLimit-Reset": "105" }), json({}));
      const sleep = vi.fn(async () => {});
      const now = () => 100_000;
      await createVercel({ ...options, fetch, sleep, now }).remove("dpl_1");
      expect(sleep.mock.calls).toEqual([[5000]]);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("should throw a RateLimitError when the limit resets too late", async () => {
      const reset = String((MAX_WAIT + 1000) / 1000);
      const fetch = responses(limited({ "X-RateLimit-Reset": reset }));
      const sleep = vi.fn(async () => {});
      const vercel = createVercel({ ...options, fetch, sleep, now: () => 0 });
      await expect(vercel.remove("dpl_1")).rejects.toThrow(RateLimitError);
      expect(sleep).not.toHaveBeenCalled();
    });

    it("should throw a RateLimitError when Vercel gives no reset time", async () => {
      const vercel = createVercel({ ...options, fetch: responses(limited({})) });
      await expect(vercel.remove("dpl_1")).rejects.toThrow(RateLimitError);
    });

    it("should throw a RateLimitError after it waits MAX_WAITS times", async () => {
      const fetch = vi.fn(async () => limited({ "Retry-After": "1" }));
      const sleep = vi.fn(async () => {});
      const vercel = createVercel({ ...options, fetch, sleep });
      await expect(vercel.remove("dpl_1")).rejects.toThrow(
        "Vercel returned 429 for DELETE /v13/deployments/dpl_1",
      );
      expect(sleep).toHaveBeenCalledTimes(MAX_WAITS);
      expect(fetch).toHaveBeenCalledTimes(MAX_WAITS + 1);
    });
  });
});
