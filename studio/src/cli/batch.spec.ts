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
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";

import { afterEach, beforeEach, describe, expect, it } from "vitest";

import videos from "../../videos";

describe("batch", { timeout: 30_000 }, () => {
  let out: string;
  beforeEach(async () => {
    out = await mkdtemp(path.join(tmpdir(), "studio-batch-"));
  });
  afterEach(async () => {
    await rm(out, { recursive: true, force: true });
  });

  it("should write the ids of a rehearsal that played and failed", async () => {
    const { id } = videos[0];
    // Node is no Core, so it exits at once and the script fails.
    const args = ["--rehearse", "--out", out, "--core-bin", process.execPath];
    const proc = spawn(
      process.execPath,
      ["--import", "tsx", "src/cli/batch.ts", id, "--exact", ...args],
      { stdio: "ignore" },
    );
    const [code] = (await once(proc, "close")) as [number | null];
    expect(code).toBe(1);
    const result = await readFile(path.join(out, "rehearsal.json"), "utf8");
    expect(JSON.parse(result)).toEqual({ played: [], failed: [id] });
  });
});
