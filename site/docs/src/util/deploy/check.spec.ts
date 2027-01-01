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
  check,
  createHolds,
  createServed,
  type Lookups,
  type Served,
  type Target,
} from "@/util/deploy/check";

const ROOT = "docs.synnaxlabs.com";

const json = (body: unknown, status = 200): Response =>
  new Response(JSON.stringify(body), { status });

// Each call answers with the next response.
const responses = (...answers: Response[]): Mock<typeof globalThis.fetch> => {
  const fetch = vi.fn<typeof globalThis.fetch>();
  for (const answer of answers) fetch.mockResolvedValueOnce(answer);
  return fetch;
};

const authorization = (fetch: Mock<typeof globalThis.fetch>): string | null =>
  new Headers(fetch.mock.calls[0][1]?.headers).get("Authorization");

// Each host maps to what it serves, and each ref to the commits it holds.
const lookups = (
  served: Record<string, Served>,
  holds: Record<string, string[]> = {},
): Lookups => ({
  served: async (host) => served[host] ?? null,
  holds: async (ref, base) => holds[ref]?.includes(base) ?? false,
});

const target = (overrides: Partial<Target> = {}): Target => ({
  version: "0.62",
  ref: "release/0.62",
  commit: "head62",
  host: ROOT,
  refs: { "0.62": "release/0.62" },
  ...overrides,
});

describe("check", () => {
  it("should pass a host that serves nothing it records", async () => {
    expect(await check(target(), lookups({}))).toBeNull();
  });

  describe("same version", () => {
    const served = { [ROOT]: { version: "0.62", commit: "side" } };

    it("should pass a commit that holds the served commit", async () => {
      expect(await check(target(), lookups(served, { head62: ["side"] }))).toBeNull();
    });

    it("should refuse a commit that lacks the served commit", async () => {
      expect(await check(target(), lookups(served))).toEqual(
        "0.62 at release/0.62 lacks side, which docs.synnaxlabs.com serves now. " +
          "Deploy a ref that holds it, or set force to replace it",
      );
    });

    it("should compare the checked-out commit, not the ref", async () => {
      const holds = { "release/0.62": ["side"] };
      expect(await check(target(), lookups(served, holds))).toEqual(
        "0.62 at release/0.62 lacks side, which docs.synnaxlabs.com serves now. " +
          "Deploy a ref that holds it, or set force to replace it",
      );
    });
  });

  describe("another version", () => {
    const served = { [ROOT]: { version: "0.62", commit: "side" } };
    const newTrain = target({
      version: "0.63",
      ref: "core/v0.63.0",
      commit: "head63",
      refs: { "0.63": "core/v0.63.0", "0.62": "release/0.62" },
    });

    it("should pass when the moved train's ref holds the served commit", async () => {
      const holds = { "release/0.62": ["side"] };
      expect(await check(newTrain, lookups(served, holds))).toBeNull();
    });

    it("should refuse when the moved train's ref lacks the served commit", async () => {
      expect(await check(newTrain, lookups(served))).toEqual(
        "0.62 at release/0.62 lacks side, which docs.synnaxlabs.com serves now, and " +
          "0.63 moves 0.62 to its own host. Deploy a ref that holds it, or set force " +
          "to replace it",
      );
    });

    it("should refuse a train that shipped after the plan", async () => {
      const newer = { [ROOT]: { version: "0.64", commit: "head64" } };
      expect(await check(newTrain, lookups(newer))).toEqual(
        "docs.synnaxlabs.com serves 0.64, which this plan does not know, such as a " +
          "train that shipped after the plan. Dispatch the deploy again, or set force " +
          "to replace it",
      );
    });
  });
});

describe("createServed", () => {
  const served = (fetch: typeof globalThis.fetch): Lookups["served"] =>
    createServed({ token: "vt", team: "team1", fetch });

  it("should read the version and commit of the deployment a host serves", async () => {
    const fetch = responses(
      json({ deploymentId: "dpl_1" }),
      json({ meta: { docsVersion: "0.62", docsCommit: "abc" } }),
    );
    expect(await served(fetch)(ROOT)).toEqual({ version: "0.62", commit: "abc" });
    expect(fetch.mock.calls.map(([url]) => url)).toEqual([
      `https://api.vercel.com/v4/aliases/${ROOT}?teamId=team1`,
      "https://api.vercel.com/v13/deployments/dpl_1?teamId=team1",
    ]);
    expect(authorization(fetch)).toEqual("Bearer vt");
  });

  it("should be null for a host that serves nothing", async () => {
    expect(await served(responses(json({}, 404)))(ROOT)).toBeNull();
  });

  it("should be null for an alias with no deployment", async () => {
    expect(await served(responses(json({ deploymentId: null })))(ROOT)).toBeNull();
  });

  it("should be null for a deployment that records no commit", async () => {
    const fetch = responses(
      json({ deploymentId: "dpl_1" }),
      json({ meta: { docsVersion: "0.62" } }),
    );
    expect(await served(fetch)(ROOT)).toBeNull();
  });

  it("should throw when the alias API fails", async () => {
    await expect(served(responses(json({}, 500)))(ROOT)).rejects.toThrow(
      "Vercel alias API returned 500",
    );
  });

  it("should throw when the deployment API fails", async () => {
    const fetch = responses(json({ deploymentId: "dpl_1" }), json({}, 403));
    await expect(served(fetch)(ROOT)).rejects.toThrow(
      "Vercel deployment API returned 403",
    );
  });
});

describe("createHolds", () => {
  const holds = (response: Response): Promise<boolean> =>
    createHolds({ fetch: responses(response) })("release/0.62", "abc");

  it.each(["ahead", "identical"])(
    "should hold the base when the ref is %s",
    async (status) => {
      expect(await holds(json({ status }))).toBe(true);
    },
  );

  it.each(["behind", "diverged"])(
    "should not hold the base when the ref is %s",
    async (status) => {
      expect(await holds(json({ status }))).toBe(false);
    },
  );

  it("should not hold the base when a ref does not exist", async () => {
    expect(await holds(json({}, 404))).toBe(false);
  });

  it("should throw when the compare API fails", async () => {
    await expect(holds(json({}, 502))).rejects.toThrow(
      "GitHub compare API returned 502",
    );
  });

  it("should compare the base to the ref with the token", async () => {
    const fetch = responses(json({ status: "ahead" }));
    await createHolds({ token: "gt", fetch })("release/0.62", "abc");
    expect(fetch.mock.calls[0][0]).toEqual(
      "https://api.github.com/repos/synnaxlabs/synnax/compare/abc...release/0.62?per_page=1",
    );
    expect(authorization(fetch)).toEqual("Bearer gt");
  });

  it("should send no token when it has none", async () => {
    const fetch = responses(json({ status: "ahead" }));
    await createHolds({ fetch })("release/0.62", "abc");
    expect(authorization(fetch)).toBeNull();
  });
});
