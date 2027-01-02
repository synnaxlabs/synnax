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

import { describe, expect, it } from "vitest";

import { portInUse } from "@/fixtures";
import { freePort } from "@/fixtures/testutil";

import { startSimulator } from "./simulator";

const node = (program: string): [string, string[]] => [
  process.execPath,
  ["-e", program],
];

describe("startSimulator", () => {
  it("should stop a simulator that runs until the stop", async () => {
    const sim = startSimulator(...node("setInterval(() => {}, 1000)"));
    await expect(sim.stop()).resolves.toBeUndefined();
  });

  it("should throw on the stop of a simulator that exited early", async () => {
    const sim = startSimulator(...node("console.error('no bus'); process.exit(3)"));
    await sim.closed;
    await expect(sim.stop()).rejects.toThrow(/exited early with 3: no bus/);
  });

  it("should throw on the stop of a simulator that failed to start", async () => {
    const sim = startSimulator("studio-missing-simulator", []);
    await sim.closed;
    await expect(sim.stop()).rejects.toThrow(/ENOENT/);
  });

  it("should stop a simulator when the script crashes", async () => {
    const port = await freePort();
    const sim = `require("node:net").createServer().listen(${port}, "127.0.0.1")`;
    const script =
      'import { portInUse } from "./src/fixtures/index.ts";\n' +
      'import { startSimulator } from "./scripts/common/simulator.ts";\n' +
      `startSimulator(process.execPath, ["-e", ${JSON.stringify(sim)}]);\n` +
      `while (!(await portInUse(${port})));\n` +
      'throw new Error("crashed after the simulator started");\n';
    const args = ["--import", "tsx", "--input-type=module", "-e", script];
    const proc = spawn(process.execPath, args, { stdio: ["ignore", "ignore", "pipe"] });
    let stderr = "";
    proc.stderr.on("data", (chunk: Buffer) => (stderr += chunk.toString()));
    await once(proc, "close");
    expect(stderr).toContain("crashed after the simulator started");
    await expect.poll(async () => await portInUse(port)).toBe(false);
  });
});
