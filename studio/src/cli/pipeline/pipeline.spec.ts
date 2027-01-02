// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { once } from "node:events";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";

import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { runCapture } from "@/cli/pipeline";

// A capture starts a browser, which takes seconds on a busy computer.
describe("runCapture", { timeout: 30_000 }, () => {
  let dir: string;
  beforeEach(async () => {
    dir = await mkdtemp(path.join(tmpdir(), "studio-pipeline-"));
  });
  afterEach(async () => {
    await rm(dir, { recursive: true, force: true });
  });

  it("should reject a script that exports an OS a capture cannot show", async () => {
    const scriptPath = path.join(dir, "script.mjs");
    await writeFile(
      scriptPath,
      'export default async () => {};\nexport const os = "Linux";\n',
    );
    await expect(
      runCapture({
        scriptPath,
        outDir: dir,
        url: "http://localhost:5173",
        theme: "dark",
        core: "external",
      }),
    ).rejects.toThrow(
      `${scriptPath} exports os = "Linux", but os must be one of macOS, Windows`,
    );
  });

  it("should reject a script that needs a dev server when no URL is given", async () => {
    const scriptPath = path.join(dir, "script.mjs");
    await writeFile(
      scriptPath,
      "export default async () => {};\nexport const devServer = true;\n",
    );
    await expect(
      runCapture({ scriptPath, outDir: dir, theme: "dark", core: "external" }),
    ).rejects.toThrow(
      `${scriptPath} shows a part of the Console that only a dev server draws. ` +
        "Start one with pnpm dev:console-vite and pass its address in --url.",
    );
  });

  it("should open the Console that the Core serves when no URL is given", async () => {
    const scriptPath = path.join(dir, "script.mjs");
    await writeFile(scriptPath, "export default async () => {};\n");
    const opened: (string | undefined)[] = [];
    const core = createServer((req, res) => {
      opened.push(req.url);
      res.setHeader("Content-Type", "text/html").end("<title>Synnax Console</title>");
    });
    core.listen(0, "localhost");
    await once(core, "listening");
    try {
      await runCapture({
        scriptPath,
        outDir: dir,
        theme: "dark",
        core: "external",
        port: (core.address() as AddressInfo).port,
        rehearsal: true,
      });
    } finally {
      core.close();
    }
    expect(opened).toContain("/");
  });
});
