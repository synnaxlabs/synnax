// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { stat } from "node:fs/promises";

import { BaseSequencer, type TestSpecification } from "vitest/node";

export interface File {
  project: string;
  path: string;
  size: number;
}

/**
 * @returns the shard, from 0, of each file. Each shard gets the same count of each
 * project's files, plus or minus one, and the same total count, plus or minus one. Each
 * project gives its files to the shards largest first, each file to the shard with the
 * fewest bytes of that project that still has room.
 */
export const deal = (files: File[], count: number): number[] => {
  const byProject = new Map<string, number[]>();
  for (const [i, { project }] of files.entries()) {
    const indices = byProject.get(project) ?? [];
    indices.push(i);
    byProject.set(project, indices);
  }
  const shards = new Array<number>(files.length);
  const totals = new Array<number>(count).fill(0);
  const ids = [...totals.keys()];
  for (const project of [...byProject.keys()].sort()) {
    const indices = byProject.get(project) ?? [];
    indices.sort(
      (a, b) =>
        files[b].size - files[a].size || files[a].path.localeCompare(files[b].path),
    );
    // The shards with the fewest files take the extra files, so the totals stay even.
    const targets = new Array<number>(count).fill(Math.floor(indices.length / count));
    const smallest = [...ids]
      .sort((a, b) => totals[a] - totals[b] || a - b)
      .slice(0, indices.length % count);
    for (const s of smallest) targets[s]++;
    const bytes = new Array<number>(count).fill(0);
    const counts = new Array<number>(count).fill(0);
    for (const i of indices) {
      let best = -1;
      for (let s = 0; s < count; s++)
        if (counts[s] < targets[s] && (best === -1 || bytes[s] < bytes[best])) best = s;
      shards[i] = best;
      bytes[best] += files[i].size;
      counts[best]++;
    }
    for (const s of ids) totals[s] += targets[s];
  }
  return shards;
};

/**
 * Shards the spec files by size. Vitest shards by a hash of each path, so one shard can
 * get twice the Chromium bytes of another, and in CI Chromium runs on only two pages.
 */
export class Sequencer extends BaseSequencer {
  override async shard(specs: TestSpecification[]): Promise<TestSpecification[]> {
    const { shard } = this.ctx.config;
    if (shard == null) return specs;
    const files = await Promise.all(
      specs.map(async ({ project, moduleId }) => ({
        project: project.name,
        path: moduleId,
        size: (await stat(moduleId)).size,
      })),
    );
    const shards = deal(files, shard.count);
    return specs.filter((_, i) => shards[i] === shard.index - 1);
  }
}
