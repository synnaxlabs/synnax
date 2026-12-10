// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readdirSync, statSync } from "node:fs";
import path from "node:path";

import { describe, expect, it } from "vitest";
import { type TestSpecification, type Vitest } from "vitest/node";

import { deal, type File, Sequencer } from "./shard.ts";

const files = (project: string, sizes: number[]): File[] =>
  sizes.map((size, i) => ({ project, path: `/${project}/${i}.spec.ts`, size }));

const sum = (shards: number[], fs: File[], shard: number, project: string): number =>
  fs.reduce(
    (total, f, i) =>
      shards[i] === shard && f.project === project ? total + f.size : total,
    0,
  );

const count = (shards: number[], fs: File[], shard: number, project: string): number =>
  fs.filter((f, i) => shards[i] === shard && f.project === project).length;

describe("deal", () => {
  it("should give each file one shard below the count", () => {
    const fs = [...files("chromium", [5, 4, 3, 2, 1]), ...files("console", [2, 1])];
    const shards = deal(fs, 3);
    expect(shards).toHaveLength(fs.length);
    shards.forEach((s) => expect(s).toBeOneOf([0, 1, 2]));
  });

  it("should give each shard the same count of each project, plus or minus one", () => {
    const fs = [
      ...files("chromium", [900, 800, 700, 1, 1, 1, 1, 1, 1, 1, 1]),
      ...files("console", [50, 40, 30, 20, 10, 5, 5]),
    ];
    const shards = deal(fs, 3);
    ["chromium", "console"].forEach((project) => {
      const counts = [0, 1, 2].map((s) => count(shards, fs, s, project));
      expect(Math.max(...counts) - Math.min(...counts)).toBeLessThanOrEqual(1);
    });
  });

  it("should give a shard its share of files when one file outweighs the rest", () => {
    const fs = files("chromium", [100, 1, 1, 1, 1, 1, 1]);
    const shards = deal(fs, 3);
    expect([0, 1, 2].map((s) => count(shards, fs, s, "chromium"))).toEqual([3, 2, 2]);
  });

  it("should give each shard the same total count, plus or minus one", () => {
    const fs = [
      ...files(
        "webkit",
        Array.from({ length: 277 }, (_, i) => 1000 - i),
      ),
      ...files("desktop-webkit", [500, 400]),
    ];
    const shards = deal(fs, 35);
    const totals = Array.from({ length: 35 }, (_, s) => shards.filter((x) => x === s));
    expect(Math.max(...totals.map((t) => t.length))).toBe(8);
    expect(Math.min(...totals.map((t) => t.length))).toBe(7);
  });

  it("should give each shard the same bytes of a project when the sizes allow", () => {
    const fs = files("chromium", [8, 7, 6, 5, 4, 3, 2, 1]);
    const shards = deal(fs, 2);
    expect([0, 1].map((s) => sum(shards, fs, s, "chromium"))).toEqual([18, 18]);
  });

  it("should put the largest files of a project on different shards", () => {
    const fs = files("chromium", [1, 100, 1, 100, 1, 100, 1, 1, 1]);
    const shards = deal(fs, 3);
    expect(new Set([shards[1], shards[3], shards[5]]).size).toBe(3);
  });

  it("should balance each project on its own", () => {
    const fs = [
      ...files("chromium", [100, 100, 100, 100]),
      ...files("console", [100, 100, 100, 100]),
    ];
    const shards = deal(fs, 2);
    [0, 1].forEach((s) => {
      expect(sum(shards, fs, s, "chromium")).toBe(200);
      expect(sum(shards, fs, s, "console")).toBe(200);
    });
  });

  it("should give a file the same shard for the files in any order", () => {
    const fs = [
      ...files("chromium", [9, 3, 7, 3, 5, 1]),
      ...files("console", [4, 4, 2, 8]),
    ];
    const shards = deal(fs, 3);
    const reversed = deal([...fs].reverse(), 3).reverse();
    expect(reversed).toEqual(shards);
  });

  it("should give the extra files of two projects to different shards", () => {
    const fs = [...files("a", [5, 1, 1]), ...files("b", [5, 1, 1])];
    const shards = deal(fs, 2);
    expect([0, 1].map((s) => shards.filter((x) => x === s).length)).toEqual([3, 3]);
  });
});

const sequencer = (shard?: { index: number; count: number }): Sequencer =>
  new Sequencer({ config: { shard } } as unknown as Vitest);

const specs: TestSpecification[] = readdirSync(import.meta.dirname)
  .filter((name) => name.endsWith(".ts"))
  .flatMap((name) =>
    ["chromium", "console"].map(
      (project) =>
        ({
          project: { name: project },
          moduleId: path.join(import.meta.dirname, name),
        }) as unknown as TestSpecification,
    ),
  );

describe("Sequencer", () => {
  it("should return every spec when Vitest runs no shards", async () => {
    expect(await sequencer().shard(specs)).toEqual(specs);
  });

  it("should give each spec to one shard", async () => {
    const shards = await Promise.all(
      [1, 2, 3].map((index) => sequencer({ index, count: 3 }).shard(specs)),
    );
    const all = shards.flat();
    expect(all).toHaveLength(specs.length);
    expect(new Set(all).size).toBe(specs.length);
  });

  it("should return the specs that deal gives to the 1-based shard index", async () => {
    const shards = deal(
      specs.map(({ project, moduleId }) => ({
        project: project.name,
        path: moduleId,
        size: statSync(moduleId).size,
      })),
      3,
    );
    const second = await sequencer({ index: 2, count: 3 }).shard(specs);
    expect(second).toEqual(specs.filter((_, i) => shards[i] === 1));
  });
});
