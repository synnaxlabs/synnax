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
import { existsSync } from "node:fs";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";

import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { runCapture } from "@/cli/pipeline";
import { portInUse } from "@/fixtures";

const freePort = async (): Promise<number> => {
  const server = createServer().listen(0, "localhost");
  await once(server, "listening");
  const { port } = server.address() as AddressInfo;
  server.close();
  await once(server, "close");
  return port;
};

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

  describe("against a Core that serves the Console", () => {
    let core: Server;
    let opened: (string | undefined)[];
    beforeEach(async () => {
      opened = [];
      core = createServer((req, res) => {
        opened.push(req.url);
        res.setHeader("Content-Type", "text/html").end("<title>Synnax Console</title>");
      });
      core.listen(0, "localhost");
      await once(core, "listening");
    });
    afterEach(() => {
      core.close();
    });

    const rehearse = async (script: string): Promise<void> => {
      const scriptPath = path.join(dir, "script.mjs");
      await writeFile(scriptPath, script);
      await runCapture({
        scriptPath,
        outDir: dir,
        theme: "dark",
        core: "external",
        port: (core.address() as AddressInfo).port,
        rehearsal: true,
      });
    };

    it("should open the Console of the Core when no URL is given", async () => {
      await rehearse("export default async () => {};\n");
      expect(opened).toContain("/");
    });

    it("should save the page where a script fails", async () => {
      await expect(
        rehearse('export default async () => { throw new Error("no button"); };\n'),
      ).rejects.toThrow("no button");
      expect(existsSync(path.join(dir, "failure.png"))).toBe(true);
      expect(await readFile(path.join(dir, "failure.html"), "utf8")).toContain(
        "<title>Synnax Console</title>",
      );
    });
  });

  it("should stop the Core when an error escapes the script", async () => {
    const coreBin = path.join(dir, "core.mjs");
    await writeFile(
      coreBin,
      `#!/usr/bin/env node
import { createServer } from "node:http";
const port = process.argv.at(process.argv.indexOf("-l") + 1).split(":")[1];
createServer((req, res) => {
  res.setHeader("Content-Type", "text/html").end("<title>Synnax Console</title>");
}).listen(Number(port), "localhost");
`,
      { mode: 0o755 },
    );
    const scriptPath = path.join(dir, "script.mjs");
    await writeFile(
      scriptPath,
      `import { spawn } from "node:child_process";
export default async (session) => {
  spawn("no-such-program");
  await session.settleWall(20_000);
};
`,
    );
    const port = await freePort();
    // The error must reach the process, so the capture needs one of its own.
    const proc = spawn(
      process.execPath,
      [
        ...["--import", "tsx", "src/cli/produce.ts", "--rehearse"],
        ...["--script", scriptPath, "--out", dir],
        ...["--core-bin", coreBin, "--port", String(port)],
      ],
      { cwd: path.resolve(import.meta.dirname, "../../.."), stdio: "ignore" },
    );
    const [code] = await once(proc, "exit");
    expect(code).toBe(1);
    expect(existsSync(path.join(dir, "failure.png"))).toBe(true);
    expect(await portInUse(port)).toBe(false);
  });
});
