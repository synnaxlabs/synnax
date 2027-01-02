// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { existsSync } from "node:fs";
import { mkdtemp, readdir, readFile, rm } from "node:fs/promises";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";
import { inflateSync } from "node:zlib";

import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { type CaptureOptions, CaptureSession } from "@/capture";

/** How long the page's server takes to answer, in real time. */
const ANSWER_MS = 1500;

/** A page with a worker that draws one frame and then goes idle. */
const PAGE = `<!doctype html><body><script>
  fetch("/answer").then(() => { document.body.innerHTML = "<p>answered</p>"; });
  new Worker("/worker.js");
</script></body>`;

const WORKER = "setTimeout(() => requestAnimationFrame(() => {}), 200);";

/** A page whose worker draws its clock as a shade of red, slower than a frame. */
const SLOW_PAGE = `<!doctype html><body style="margin: 0">
<canvas width="320" height="180"></canvas><script>
  const canvas = document.querySelector("canvas").transferControlToOffscreen();
  new Worker("/slow.js").postMessage(canvas, [canvas]);
</script></body>`;

const SLOW_WORKER = `onmessage = ({ data }) => {
  const ctx = data.getContext("2d");
  const draw = () => {
    ctx.fillStyle = "rgb(" + (Math.round(Date.now()) % 256) + ", 0, 0)";
    ctx.fillRect(0, 0, 320, 180);
    const random = new Uint8Array(65536);
    for (let i = 0; i < 1200; i++) crypto.getRandomValues(random);
    requestAnimationFrame(draw);
  };
  setTimeout(() => requestAnimationFrame(draw), 200);
};`;

/** The type of a PNG chunk that holds pixels. */
const PIXELS = 0x49444154;

/** redOf returns the red of the first pixel of a PNG, which no row filter changes. */
const redOf = (png: Buffer): number => {
  const data: Buffer[] = [];
  for (let at = 8; at < png.length;) {
    const end = at + 8 + png.readUInt32BE(at);
    if (png.readUInt32BE(at + 4) === PIXELS) data.push(png.subarray(at + 8, end));
    at = end + 4;
  }
  return inflateSync(Buffer.concat(data))[1];
};

/** A page with the border width of the Console's theme. */
const THEME_PAGE = `<!doctype html><head><style>
  :root { --pluto-border-width: 1px; }
  @media (resolution >= 2dppx) { :root { --pluto-border-width: 0.5px; } }
</style></head><body></body>`;

/** The page that a Core built without the Console serves. */
const NO_CONSOLE = await readFile(
  path.join(import.meta.dirname, "../../../core/pkg/console/fallback.html"),
);

// Each spec starts a browser, which takes seconds on a busy computer.
describe("CaptureSession", { timeout: 30_000 }, () => {
  let dir: string;
  let server: Server;
  let url: string;
  beforeEach(async () => {
    dir = await mkdtemp(path.join(tmpdir(), "studio-rig-"));
    server = createServer((req, res) => {
      if (req.url === "/answer") setTimeout(() => res.end("ok"), ANSWER_MS);
      else if (req.url === "/worker.js")
        res.setHeader("Content-Type", "text/javascript").end(WORKER);
      else if (req.url === "/slow.js")
        res.setHeader("Content-Type", "text/javascript").end(SLOW_WORKER);
      else if (req.url === "/slow")
        res.setHeader("Content-Type", "text/html").end(SLOW_PAGE);
      else if (req.url === "/theme")
        res.setHeader("Content-Type", "text/html").end(THEME_PAGE);
      else
        res
          .setHeader("Content-Type", "text/html")
          .end(req.url === "/no-console" ? NO_CONSOLE : PAGE);
    });
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    url = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  });
  afterEach(async () => {
    server.close();
    await rm(dir, { recursive: true, force: true });
  });

  const launch = async (opts: Partial<CaptureOptions> = {}): Promise<CaptureSession> =>
    await CaptureSession.launch({ url, outDir: dir, width: 320, height: 180, ...opts });

  it("should save one picture per frame and the timeline", async () => {
    const session = await launch();
    session.startRecording();
    await session.hold(100);
    const { meta } = await session.finish();
    expect(meta.frames).toBe(6);
    expect(await readdir(path.join(dir, "frames"))).toHaveLength(6);
    expect(existsSync(path.join(dir, "timeline.json"))).toBe(true);
  });

  it("should save frames at the device scale and keep the page at it", async () => {
    const session = await launch({ dsf: 2 });
    session.startRecording();
    await session.hold(50);
    expect(await session.page.evaluate(() => window.devicePixelRatio)).toBe(2);
    await session.finish();
    const frame = await readFile(path.join(dir, "frames", "000002.png"));
    expect([frame.readUInt32BE(16), frame.readUInt32BE(20)]).toEqual([640, 360]);
  });

  it("should draw the edges of the Console at one width at any scale", async () => {
    const session = await launch({ url: `${url}/theme`, dsf: 2 });
    const width = await session.page.evaluate(() =>
      getComputedStyle(document.documentElement).getPropertyValue(
        "--pluto-border-width",
      ),
    );
    await session.finish();
    expect(width).toBe("1px");
  });

  it("should show what a slow worker draws at the time of each frame", async () => {
    const session = await launch({ url: `${url}/slow` });
    await session.settleWall(500);
    session.startRecording();
    const expected: number[] = [];
    for (let i = 0; i < 12; i++) {
      await session.tick();
      expected.push(Math.round(session.now().milliseconds) % 256);
    }
    await session.finish();
    const names = (await readdir(path.join(dir, "frames"))).sort();
    const reds = await Promise.all(
      names.map(async (name) => redOf(await readFile(path.join(dir, "frames", name)))),
    );
    expect(reds).toEqual(expected);
  });

  it("should fail when the last frame cannot be saved", async () => {
    const session = await launch();
    await rm(path.join(dir, "frames"), { recursive: true });
    session.startRecording();
    await session.tick();
    // The write fails here, while nothing awaits it. Vitest fails on an error that
    // escapes.
    await session.settleWall(100);
    await expect(session.finish()).rejects.toThrow("ENOENT");
  });

  it("should count frames but save none in a rehearsal", async () => {
    const session = await launch({ rehearsal: true });
    session.startRecording();
    await session.hold(100);
    const { meta } = await session.finish();
    expect(meta.frames).toBe(6);
    expect(await readdir(path.join(dir, "frames"))).toHaveLength(0);
    expect(existsSync(path.join(dir, "timeline.json"))).toBe(false);
  });

  it.each([
    { name: "recording", rehearsal: false },
    { name: "rehearsal", rehearsal: true },
  ])("should give each live frame of a $name a fixed share of real time", async (c) => {
    const session = await launch({ live: true, rehearsal: c.rehearsal });
    session.startRecording();
    await session.tick();
    const start = performance.now();
    await session.hold(100);
    const elapsed = performance.now() - start;
    await session.finish();
    expect(elapsed).toBeGreaterThanOrEqual(6 * 170 - 20);
  });

  it("should fail at once on a Core built without the Console", async () => {
    await expect(launch({ url: `${url}/no-console` })).rejects.toThrow(
      "was built without the Console",
    );
  });

  it("should take a still while the workers of the page are idle", async () => {
    const session = await launch();
    await session.settleWall(500);
    await session.still("window");
    await session.finish();
    expect(await readdir(path.join(dir, "stills"))).toEqual([
      "regions.json",
      "window.webp",
    ]);
  });

  it("should not let the virtual clock outrun real time", async () => {
    const session = await launch({ rehearsal: true });
    try {
      // 180 frames are 3 s, and the server answers in half of that.
      await session.waitFor(session.page.getByText("answered"), 180);
    } finally {
      await session.finish();
    }
  });
});
