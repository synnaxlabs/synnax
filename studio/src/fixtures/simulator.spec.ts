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
import { chmod, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";

import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { portInUse } from "@/fixtures";
import { freePort } from "@/fixtures/testutil";

describe("simulator", { timeout: 30_000 }, () => {
  let dir: string;
  beforeEach(async () => {
    dir = await mkdtemp(path.join(tmpdir(), "studio-simulator-"));
  });
  afterEach(async () => {
    await rm(dir, { recursive: true, force: true });
  });

  it("should stop its server when the script crashes", async () => {
    const port = await freePort();
    // Stands in for uv, which starts the real server.
    const uv = path.join(dir, "uv");
    await writeFile(
      uv,
      "#!/usr/bin/env node\n" +
        `require("node:net").createServer().listen(${port}, "127.0.0.1");\n`,
    );
    await chmod(uv, 0o755);
    const script = path.join(dir, "script.mjs");
    await writeFile(
      script,
      `import { simulator } from "${path.resolve("src/fixtures/index.ts")}";\n` +
        `await simulator({ protocol: "modbus", port: ${port} });\n` +
        'throw new Error("crashed after the server started");\n',
    );
    const proc = spawn(process.execPath, ["--import", "tsx", script], {
      env: { ...process.env, PATH: `${dir}${path.delimiter}${process.env.PATH}` },
      stdio: ["ignore", "ignore", "pipe"],
    });
    let stderr = "";
    proc.stderr.on("data", (chunk: Buffer) => (stderr += chunk.toString()));
    await once(proc, "close");
    expect(stderr).toContain("crashed after the server started");
    await expect.poll(async () => await portInUse(port)).toBe(false);
  });
});
