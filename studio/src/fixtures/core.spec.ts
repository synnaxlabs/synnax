// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { chmod, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";

import { TimeSpan } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { startCore } from "@/fixtures";
import { freePort } from "@/fixtures/testutil";

/** alive returns true while a process with the id exists. */
const alive = (pid: number): boolean => {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
};

describe("startCore", () => {
  let dir: string;
  beforeEach(async () => {
    dir = await mkdtemp(path.join(tmpdir(), "studio-core-"));
  });
  afterEach(async () => {
    await rm(dir, { recursive: true, force: true });
  });

  it("should stop a Core that does not become ready in time", async () => {
    const binary = path.join(dir, "core");
    const pidFile = path.join(dir, "pid");
    await writeFile(binary, `#!/bin/sh\necho $$ > "${pidFile}"\nexec sleep 60\n`);
    await chmod(binary, 0o755);
    const port = await freePort();
    await expect(
      startCore({ binary, port, outDir: dir, readyTimeout: TimeSpan.seconds(1) }),
    ).rejects.toThrow(`core did not become ready on port ${port} within 1s`);
    expect(alive(Number(await readFile(pidFile, "utf8")))).toBe(false);
  });
});
