// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, type Mock, vi } from "vitest";

import { createVercel, type Deployment, prune, type Vercel } from "@/util/deploy/prune";

const DAY = 24 * 60 * 60 * 1000;
const NOW = 100 * DAY;
const OPTIONS = { now: NOW, keep: 7 * DAY, limit: 200 };

const json = (body: unknown, status = 200): Response =>
  new Response(JSON.stringify(body), { status });

// Each call answers with the next response.
const responses = (...answers: Response[]): Mock<typeof globalThis.fetch> => {
  const fetch = vi.fn<typeof globalThis.fetch>();
  answers.forEach((answer) => fetch.mockResolvedValueOnce(answer));
  return fetch;
};

const fake = (deployments: Deployment[], served: string[] = []) => {
  const removed: string[] = [];
  const vercel: Vercel = {
    deployments: async () => deployments,
    served: async () => new Set(served),
    remove: async (id) => {
      removed.push(id);
    },
  };
  return { vercel, removed };
};

const daysAgo = (id: string, days: number): Deployment => ({
  id,
  created: NOW - days * DAY,
});

describe("prune", () => {
  it("should remove a deployment that no domain serves and that is old", async () => {
    const { vercel, removed } = fake([daysAgo("old", 8)]);
    expect(await prune(vercel, OPTIONS)).toEqual(["old"]);
    expect(removed).toEqual(["old"]);
  });

  it("should keep a deployment that a domain serves, however old", async () => {
    const { vercel, removed } = fake([daysAgo("v0-60", 400)], ["v0-60"]);
    expect(await prune(vercel, OPTIONS)).toEqual([]);
    expect(removed).toEqual([]);
  });

  it("should keep a deployment younger than keep", async () => {
    const { vercel, removed } = fake([daysAgo("new", 6)]);
    expect(await prune(vercel, OPTIONS)).toEqual([]);
    expect(removed).toEqual([]);
  });

  it("should remove the oldest deployments first, up to the limit", async () => {
    const { vercel, removed } = fake([
      daysAgo("b", 9),
      daysAgo("c", 8),
      daysAgo("a", 10),
    ]);
    expect(await prune(vercel, { ...OPTIONS, limit: 2 })).toEqual(["a", "b"]);
    expect(removed).toEqual(["a", "b"]);
  });

  it("should remove nothing when it cannot read what the domains serve", async () => {
    const { vercel, removed } = fake([daysAgo("old", 8)]);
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
          deployments: [{ uid: "dpl_2", created: 2 }],
          pagination: { next: 2 },
        }),
        json({
          deployments: [{ uid: "dpl_1", created: 1 }],
          pagination: { next: null },
        }),
      );
      const vercel = createVercel({ ...options, fetch });
      expect(await vercel.deployments()).toEqual([
        { id: "dpl_2", created: 2 },
        { id: "dpl_1", created: 1 },
      ]);
      expect(fetch.mock.calls.map(([url]) => url)).toEqual([
        "https://api.vercel.com/v6/deployments?projectId=prj_1&target=production" +
          "&limit=100&teamId=team_1",
        "https://api.vercel.com/v6/deployments?projectId=prj_1&target=production" +
          "&limit=100&until=2&teamId=team_1",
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
        json({ domains: [{ name: "docs.synnaxlabs.com" }, { name: "next.docs.x" }] }),
        json({ deploymentId: "dpl_root" }),
        json({ deploymentId: "dpl_next" }),
      );
      const vercel = createVercel({ ...options, fetch });
      expect(await vercel.served()).toEqual(new Set(["dpl_root", "dpl_next"]));
      expect(fetch.mock.calls[1][0]).toEqual(
        "https://api.vercel.com/v4/aliases/docs.synnaxlabs.com?teamId=team_1",
      );
    });

    it("should throw when a domain serves no deployment", async () => {
      const fetch = responses(
        json({ domains: [{ name: "v0-63.docs.synnaxlabs.com" }] }),
        json({}, 404),
      );
      const vercel = createVercel({ ...options, fetch });
      await expect(vercel.served()).rejects.toThrow("Vercel returned 404");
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
  });
});
