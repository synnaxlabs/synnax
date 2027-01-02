// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { spawn } from "node:child_process";
import { once } from "node:events";
import { readFile, rm } from "node:fs/promises";
import path from "node:path";

import { describe, expect, it } from "vitest";

import videos from "../../videos";

describe("batch", { timeout: 30_000 }, () => {
  it("should write the ids of a rehearsal that played and failed", async () => {
    const file = path.join(import.meta.dirname, "../../out/rehearsal.json");
    await rm(file, { force: true });
    const { id } = videos[0];
    // Node is no Core, so it exits at once and the script fails.
    const args = ["--rehearse", "--exact", id, "--core-bin", process.execPath];
    const proc = spawn(
      process.execPath,
      ["--import", "tsx", path.join(import.meta.dirname, "batch.ts"), ...args],
      { stdio: "ignore" },
    );
    const [code] = (await once(proc, "close")) as [number | null];
    expect(code).toBe(1);
    expect(JSON.parse(await readFile(file, "utf8"))).toEqual({
      played: [],
      failed: [id],
    });
  });
});
