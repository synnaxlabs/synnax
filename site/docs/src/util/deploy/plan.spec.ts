// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { type Live, type Lookups, plan } from "@/util/deploy/plan";

const NEWEST: Record<string, string> = {
  "0.63": "0.63.0",
  "0.62": "0.62.1",
  "0.61": "0.61.0",
  "0.60": "0.60.1",
};

// Each ref maps to the tags and commits it holds, and each host to what it serves.
const lookups = (
  trains: string[],
  refs: Record<string, string[]> = {},
  served: Record<string, Live> = {},
): Lookups => ({
  trains: async () => trains,
  newest: async (train) => NEWEST[train],
  holds: async (ref, base) => refs[ref]?.includes(base) ?? false,
  live: async (host) => served[host] ?? null,
});

describe("plan", () => {
  it("should build next from main and each train from its newest tag", async () => {
    expect(
      await plan(["next", "latest", "previous"], {}, lookups(["0.63", "0.62"])),
    ).toEqual([
      { version: "next", ref: "main", host: "next.docs.synnaxlabs.com" },
      { version: "0.63", ref: "core/v0.63.0", host: "docs.synnaxlabs.com" },
      { version: "0.62", ref: "core/v0.62.1", host: "v0-62.docs.synnaxlabs.com" },
    ]);
  });

  it("should build a train from a branch that holds its newest tag", async () => {
    const refs = { "release/0.62": ["core/v0.62.0", "core/v0.62.1"] };
    expect(await plan(["0.62"], {}, lookups(["0.63", "0.62"], refs))).toEqual([
      {
        version: "0.62",
        ref: "release/0.62",
        host: "v0-62.docs.synnaxlabs.com",
      },
    ]);
  });

  it("should build a train from its newest tag when the branch lacks it", async () => {
    const refs = { "release/0.62": ["core/v0.62.0"] };
    const [{ ref }] = await plan(["0.62"], {}, lookups(["0.63", "0.62"], refs));
    expect(ref).toEqual("core/v0.62.1");
  });

  it.each(["0.60", "0.61"])(
    "should reject frozen train %s with no ref",
    async (train) => {
      await expect(
        plan([train], {}, lookups(["0.62", "0.61", "0.60"])),
      ).rejects.toThrow(`Train ${train} is frozen, so it builds only from a given ref`);
    },
  );

  it("should leave a frozen train out of previous", async () => {
    const deployments = await plan(
      ["next", "latest", "previous"],
      {},
      lookups(["0.62", "0.61", "0.60"]),
    );
    expect(deployments.map(({ version }) => version)).toEqual(["next", "0.62"]);
  });

  it("should skip a frozen changed train", async () => {
    const deployments = await plan(
      ["next", "latest"],
      { changed: "0.61" },
      lookups(["0.62", "0.61", "0.60"]),
    );
    expect(deployments.map(({ version }) => version)).toEqual(["next", "0.62"]);
  });

  it("should deploy a version once", async () => {
    const deployments = await plan(["latest", "0.63"], {}, lookups(["0.63"]));
    expect(deployments.map(({ version }) => version)).toEqual(["0.63"]);
  });

  it("should add no previous train while only one exists", async () => {
    const deployments = await plan(["latest", "previous"], {}, lookups(["0.63"]));
    expect(deployments.map(({ version }) => version)).toEqual(["0.63"]);
  });

  it("should add a changed train that has a site", async () => {
    const deployments = await plan(
      ["next", "latest"],
      { changed: "0.62" },
      lookups(["0.63", "0.62"]),
    );
    expect(deployments.map(({ version }) => version)).toEqual(["next", "0.63", "0.62"]);
  });

  it("should skip a changed train with no site", async () => {
    const deployments = await plan(
      ["next", "latest"],
      { changed: "0.64" },
      lookups(["0.63", "0.62"]),
    );
    expect(deployments.map(({ version }) => version)).toEqual(["next", "0.63"]);
  });

  it("should deploy a changed train alone from its branch", async () => {
    const refs = { "release/0.62": ["core/v0.62.1"] };
    expect(await plan([], { changed: "0.62" }, lookups(["0.62"], refs))).toEqual([
      { version: "0.62", ref: "release/0.62", host: "docs.synnaxlabs.com" },
    ]);
  });

  describe("live pages", () => {
    const ROOT = "docs.synnaxlabs.com";
    const served = { [ROOT]: { version: "0.62", commit: "abc123" } };

    it("should refuse a ref that lacks the commit its host serves", async () => {
      const refs = { "release/0.62": ["core/v0.62.1"] };
      await expect(
        plan(["latest"], {}, lookups(["0.62"], refs, served)),
      ).rejects.toThrow(
        "0.62 at release/0.62 lacks abc123, which docs.synnaxlabs.com serves now. " +
          "Deploy a ref that holds it, or set force to replace it.",
      );
    });

    it("should deploy a ref that holds the commit its host serves", async () => {
      const refs = { "release/0.62": ["core/v0.62.1", "abc123"] };
      const [{ ref }] = await plan(["latest"], {}, lookups(["0.62"], refs, served));
      expect(ref).toEqual("release/0.62");
    });

    it("should deploy a ref that lacks the served commit when forced", async () => {
      const deployments = await plan(
        ["0.62"],
        { ref: "def456", force: true },
        lookups(["0.62"], {}, served),
      );
      expect(deployments).toEqual([{ version: "0.62", ref: "def456", host: ROOT }]);
    });

    it("should deploy a new train over the version its host serves", async () => {
      const [{ version, ref }] = await plan(
        ["latest"],
        {},
        lookups(["0.63", "0.62"], {}, served),
      );
      expect({ version, ref }).toEqual({ version: "0.63", ref: "core/v0.63.0" });
    });

    it("should name each version that would lose live pages", async () => {
      const both = {
        ...served,
        "next.docs.synnaxlabs.com": { version: "next", commit: "fed987" },
      };
      await expect(
        plan(["next", "latest"], {}, lookups(["0.62"], {}, both)),
      ).rejects.toThrow(
        "next at main lacks fed987, which next.docs.synnaxlabs.com serves now; " +
          "0.62 at core/v0.62.1 lacks abc123, which docs.synnaxlabs.com serves now.",
      );
    });
  });

  it("should build one version from a given ref", async () => {
    expect(await plan(["0.60"], { ref: "abc123" }, lookups(["0.61", "0.60"]))).toEqual([
      { version: "0.60", ref: "abc123", host: "v0-60.docs.synnaxlabs.com" },
    ]);
  });

  it("should reject a ref with more than one version", async () => {
    await expect(
      plan(["next", "latest"], { ref: "abc123" }, lookups(["0.63"])),
    ).rejects.toThrow("A ref builds exactly one version, not 2");
  });

  it("should reject a train with no site", async () => {
    await expect(plan(["0.64"], {}, lookups(["0.63"]))).rejects.toThrow(
      "Train 0.64 has no docs site",
    );
  });

  it("should reject a plan when no train has a site", async () => {
    await expect(plan(["latest"], {}, lookups([]))).rejects.toThrow(
      "No train has a docs site",
    );
  });
});
