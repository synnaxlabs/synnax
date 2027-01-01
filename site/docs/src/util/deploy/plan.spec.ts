// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { type Deployment, type Lookups, plan } from "@/util/deploy/plan";

const NEWEST: Record<string, string> = {
  "0.63": "0.63.0",
  "0.62": "0.62.1",
  "0.61": "0.61.0",
  "0.60": "0.60.1",
};

// Each ref maps to the tags it holds.
const lookups = (trains: string[], refs: Record<string, string[]> = {}): Lookups => ({
  trains: async () => trains,
  newest: async (train) => NEWEST[train],
  holds: async (ref, base) => refs[ref]?.includes(base) ?? false,
});

const deploy = async (...args: Parameters<typeof plan>): Promise<Deployment[]> =>
  (await plan(...args)).deployments;

describe("plan", () => {
  it("should build next from main and each train from its newest tag", async () => {
    expect(
      await deploy(["next", "latest", "previous"], {}, lookups(["0.63", "0.62"])),
    ).toEqual([
      { version: "next", ref: "main", host: "next.docs.synnaxlabs.com" },
      { version: "0.63", ref: "core/v0.63.0", host: "docs.synnaxlabs.com" },
      { version: "0.62", ref: "core/v0.62.1", host: "v0-62.docs.synnaxlabs.com" },
    ]);
  });

  it("should build a train from a branch that holds its newest tag", async () => {
    const refs = { "release/0.62": ["core/v0.62.0", "core/v0.62.1"] };
    expect(await deploy(["0.62"], {}, lookups(["0.63", "0.62"], refs))).toEqual([
      {
        version: "0.62",
        ref: "release/0.62",
        host: "v0-62.docs.synnaxlabs.com",
      },
    ]);
  });

  it("should build a train from its newest tag when the branch lacks it", async () => {
    const refs = { "release/0.62": ["core/v0.62.0"] };
    const [{ ref }] = await deploy(["0.62"], {}, lookups(["0.63", "0.62"], refs));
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
    const deployments = await deploy(
      ["next", "latest", "previous"],
      {},
      lookups(["0.62", "0.61", "0.60"]),
    );
    expect(deployments.map(({ version }) => version)).toEqual(["next", "0.62"]);
  });

  it("should skip a frozen changed train", async () => {
    const deployments = await deploy(
      ["next", "latest"],
      { changed: "0.61" },
      lookups(["0.62", "0.61", "0.60"]),
    );
    expect(deployments.map(({ version }) => version)).toEqual(["next", "0.62"]);
  });

  it("should deploy a version once", async () => {
    const deployments = await deploy(["latest", "0.63"], {}, lookups(["0.63"]));
    expect(deployments.map(({ version }) => version)).toEqual(["0.63"]);
  });

  it("should add no previous train while only one exists", async () => {
    const deployments = await deploy(["latest", "previous"], {}, lookups(["0.63"]));
    expect(deployments.map(({ version }) => version)).toEqual(["0.63"]);
  });

  it("should add a changed train that has a site", async () => {
    const deployments = await deploy(
      ["next", "latest"],
      { changed: "0.62" },
      lookups(["0.63", "0.62"]),
    );
    expect(deployments.map(({ version }) => version)).toEqual(["next", "0.63", "0.62"]);
  });

  it("should skip a changed train with no site", async () => {
    const deployments = await deploy(
      ["next", "latest"],
      { changed: "0.64" },
      lookups(["0.63", "0.62"]),
    );
    expect(deployments.map(({ version }) => version)).toEqual(["next", "0.63"]);
  });

  it("should deploy a changed train alone from its branch", async () => {
    const refs = { "release/0.62": ["core/v0.62.1"] };
    expect(await deploy([], { changed: "0.62" }, lookups(["0.62"], refs))).toEqual([
      { version: "0.62", ref: "release/0.62", host: "docs.synnaxlabs.com" },
    ]);
  });

  it("should deploy a pushed train alone from its branch", async () => {
    const refs = { "release/0.62": ["core/v0.62.1"] };
    expect(
      await deploy([], { pushed: "release/0.62" }, lookups(["0.62"], refs)),
    ).toEqual([{ version: "0.62", ref: "release/0.62", host: "docs.synnaxlabs.com" }]);
  });

  it("should reject a push to a branch that lacks the train's newest tag", async () => {
    const refs = { "release/0.62": ["core/v0.62.0"] };
    await expect(
      plan([], { pushed: "release/0.62" }, lookups(["0.62"], refs)),
    ).rejects.toThrow(
      "release/0.62 lacks core/v0.62.1, so a push to it cannot deploy 0.62. Merge " +
        "the tag into the branch",
    );
  });

  it("should skip a pushed frozen train", async () => {
    expect(
      await deploy([], { pushed: "release/0.61" }, lookups(["0.62", "0.61"])),
    ).toEqual([]);
  });

  it("should give the ref of each train that is not frozen", async () => {
    const refs = { "release/0.62": ["core/v0.62.1"] };
    const planned = await plan(["next"], {}, lookups(["0.63", "0.62", "0.61"], refs));
    expect(planned.refs).toEqual({ "0.63": "core/v0.63.0", "0.62": "release/0.62" });
  });

  it("should keep the ref of a train when a given ref builds it", async () => {
    const planned = await plan(["0.62"], { ref: "abc123" }, lookups(["0.62"]));
    expect(planned).toEqual({
      deployments: [{ version: "0.62", ref: "abc123", host: "docs.synnaxlabs.com" }],
      refs: { "0.62": "core/v0.62.1" },
    });
  });

  it("should build one version from a given ref", async () => {
    expect(
      await deploy(["0.60"], { ref: "abc123" }, lookups(["0.61", "0.60"])),
    ).toEqual([{ version: "0.60", ref: "abc123", host: "v0-60.docs.synnaxlabs.com" }]);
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
