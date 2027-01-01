// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import path from "node:path";
import { parseArgs } from "node:util";

import { run } from "@/cli/common";
import { loadTimeline, runCapture, runRender } from "@/cli/pipeline";
import type { Timeline } from "@/timeline";

const usage = `usage: pnpm produce --script <path> --out <dir> [options]
  --script <path>   video script module (default export: async (session) => {})
  --out <dir>       output directory for frames, timeline, and video
  --url <url>       Console URL (default http://localhost:5173)
  --desktop-url <url>  Console URL of a Desktop build (VITE_DESKTOP=true), for
                    scripts that export desktop (default http://localhost:5175)
  --core <mode>     ephemeral | external (default ephemeral): ephemeral starts a
                    fresh in-memory core for the capture; external uses whatever
                    is already listening on --port
  --core-bin <path> synnax binary for --core ephemeral (default: $SYNNAX_CORE_BIN
                    or core/synnax found walking up from the studio)
  --port <n>        core port (default 9095 ephemeral, 9090 external); the dev
                    Console is pointed at it via its dev-connection override
  --theme <t>       light | dark (default light)
  --width <px>      capture viewport width in CSS px (default 1600)
  --height <px>     capture viewport height in CSS px (default 900)
  --dsf <n>         capture device scale factor (default 2)
  --target <t>      output width: 1080p | 1440p | 4k | <pixels> (default 1080p)
  --draft           fast review render: higher crf + fast encoder preset
  --hide-caret      hide the text caret during capture
  --headed          run the capture browser headed
  --insecure        accept self-signed certificates from the capture Core
  --skip-capture    reuse <out>/timeline.json and frames from a prior run
  --capture-only    stop after capture (no render)
  --rehearse        play the script without recording, to check that it works`;

const parseDim = (flag: string, value: string): number => {
  const n = Number(value);
  if (!Number.isFinite(n) || n <= 0) throw new Error(`invalid ${flag}: ${value}`);
  return n;
};

const main = async (): Promise<void> => {
  const { values } = parseArgs({
    options: {
      script: { type: "string" },
      out: { type: "string" },
      url: { type: "string", default: "http://localhost:5173" },
      "desktop-url": { type: "string" },
      core: { type: "string", default: "ephemeral" },
      "core-bin": { type: "string" },
      port: { type: "string" },
      theme: { type: "string", default: "light" },
      width: { type: "string" },
      height: { type: "string" },
      dsf: { type: "string" },
      target: { type: "string" },
      draft: { type: "boolean", default: false },
      "hide-caret": { type: "boolean", default: false },
      headed: { type: "boolean", default: false },
      insecure: { type: "boolean", default: false },
      "skip-capture": { type: "boolean", default: false },
      "capture-only": { type: "boolean", default: false },
      rehearse: { type: "boolean", default: false },
    },
  });
  if (values.script == null || values.out == null) {
    console.error(usage);
    process.exit(1);
  }
  const outDir = path.resolve(values.out);
  const theme = values.theme === "dark" ? "dark" : "light";

  let timeline: Timeline;
  if (values["skip-capture"]) {
    console.log("reusing existing capture");
    timeline = await loadTimeline(outDir);
  } else {
    console.log(values.rehearse ? "rehearsing..." : "capturing...");
    timeline = await runCapture({
      scriptPath: values.script,
      outDir,
      url: values.url,
      desktopUrl: values["desktop-url"],
      theme,
      headed: values.headed,
      insecure: values.insecure,
      hideCaret: values["hide-caret"],
      rehearsal: values.rehearse,
      core: values.core === "external" ? "external" : "ephemeral",
      coreBin: values["core-bin"],
      ...(values.port != null && { port: parseDim("--port", values.port) }),
      ...(values.width != null && { width: parseDim("--width", values.width) }),
      ...(values.height != null && { height: parseDim("--height", values.height) }),
      ...(values.dsf != null && { dsf: parseDim("--dsf", values.dsf) }),
    });
    if (values.rehearse) {
      console.log("played to the end");
      return;
    }
    const seconds = (timeline.meta.frames / timeline.meta.fps).toFixed(1);
    console.log(`captured ${timeline.meta.frames} frames, ${seconds} s of video`);
  }

  if (values["capture-only"]) return;

  // Name the video after the out path's last segment, beside its capture directory:
  // `--out .../client/ranges/create` writes create-<theme>.mp4.
  const outputLocation = path.join(
    path.dirname(outDir),
    `${path.basename(outDir)}-${theme}.mp4`,
  );
  console.log(`rendering ${timeline.meta.frames} frames...`);
  await runRender({
    timeline,
    captureDir: outDir,
    outputLocation,
    target: values.target,
    draft: values.draft,
    onProgress: (progress) => {
      if (Math.round(progress * 100) % 10 === 0)
        process.stdout.write(`\r${Math.round(progress * 100)}%`);
    },
  });
  console.log(`\nwrote ${outputLocation}`);
};

run(main);
