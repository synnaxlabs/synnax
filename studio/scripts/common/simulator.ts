// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { spawn } from "node:child_process";

/**
 * startSimulator runs a simulator program. Its stop throws when the program failed to
 * start or exited before the stop, so a shot never passes with no simulated data.
 * `closed` resolves when the program's process closes.
 */
export const startSimulator = (
  command: string,
  args: string[],
): { stop: () => Promise<void>; closed: Promise<void> } => {
  const sim = spawn(command, args, { stdio: ["ignore", "ignore", "pipe"] });
  // A script that fails may not reach the stop.
  process.once("exit", () => sim.kill("SIGKILL"));
  let stderr = "";
  sim.stderr.on("data", (chunk: Buffer) => (stderr += chunk.toString()));
  let failure: Error | null = null;
  sim.on("error", (err) => (failure = err));
  let stopping = false;
  const exited = new Promise<void>((resolve) =>
    sim.once("close", (code, signal) => {
      if (!stopping && failure == null)
        failure = new Error(
          `${command} exited early with ${code ?? signal}: ${stderr.trim()}`,
        );
      resolve();
    }),
  );
  return {
    closed: exited,
    stop: async () => {
      stopping = true;
      if (sim.exitCode == null && sim.signalCode == null && failure == null) {
        sim.kill("SIGTERM");
        await exited;
      }
      if (failure != null) throw failure;
    },
  };
};
