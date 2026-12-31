// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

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
});
