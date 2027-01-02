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
import { mkdir, readdir, readFile, rename, rm, writeFile } from "node:fs/promises";
import path from "node:path";
import { createInterface } from "node:readline";
import { parseArgs } from "node:util";

import {
  OUT_ROOT,
  parsePositive,
  readStamp,
  ROOT,
  run,
  select,
  type Stamp,
  stampFile,
  type Theme,
  THEMES,
} from "@/cli/common";
import { entryHash, versionOf } from "@/cli/hash";
import { loadTimeline, runRender, STUDIO_PORT, withCompositor } from "@/cli/pipeline";
import { eachTheme, schedule } from "@/cli/schedule";
import { type Entry, stillsDir, videoName } from "@/manifest";

const usage = `usage: pnpm batch [filter] [options]
Produces every manifest entry (videos.ts) whose id contains [filter]: for each,
captures light and dark against fresh ephemeral cores and renders the themed
pair into the consolidated out/videos/ directory. A stills entry skips the render:
its stills land in out/stills/<id>/, and their regions at the entry's regions path.
Entries whose script, the modules it imports from scripts/, and options are
unchanged since their last successful production are skipped.
  --exact           treat [filter] as a comma-separated list of full ids instead of
                    a substring
  --draft           fast review renders: higher crf + fast encoder preset
  --force           re-produce even when unchanged
  --rehearse        play the light theme of each entry without recording, changed or
                    not, to check that its script still works, and write the ids that
                    played and failed to rehearsal.json
  --out <dir>       folder for the logs and the result of a rehearsal (default: out)
  --keep-frames     keep captured frames after a successful render (default:
                    pruned, since each theme's frames run to gigabytes)
  --list            print matching entries and exit
  --url <url>       Console URL, such as a dev server (default: the Console that the
                    capture's Core serves)
  --desktop-url <url>  Console URL of a Desktop build (VITE_DESKTOP=true), for
                    scripts that export desktop (default http://localhost:5175)
  --core-bin <path> synnax binary for the ephemeral cores
  --port <n>        first core port for the ephemeral cores (default 9095); each job
                    takes two, one per theme
  --jobs <n>        entries to produce concurrently (default 1). Entries pinning a
                    port or marked serial produce first, one at a time and one
                    theme at a time`;

const paths = (entry: Entry) => ({
  captureDir: (theme: Theme) => path.join(OUT_ROOT, entry.id, theme),
  video: (theme: Theme) => path.join(OUT_ROOT, videoName(entry.id, theme)),
  stills: path.join(OUT_ROOT, stillsDir(entry.id)),
});

const PRODUCE = path.join(import.meta.dirname, "produce.ts");

interface Options {
  url?: string;
  desktopUrl?: string;
  draft: boolean;
  keepFrames: boolean;
  coreBin?: string;
}

interface CaptureOptions extends Options {
  entry: Entry;
  theme: Theme;
  port: number;
  outDir: string;
  /** Plays the script without recording it. */
  rehearsal?: boolean;
}

/**
 * capture plays one theme of an entry in a child process and logs its output. Each
 * capture points its fixtures at its Core through a process-wide environment variable,
 * so captures must not share a process.
 */
const capture = async ({
  entry,
  theme,
  port,
  outDir,
  rehearsal = false,
  url,
  desktopUrl,
  coreBin,
}: CaptureOptions): Promise<void> => {
  const args = [
    ...process.execArgv,
    PRODUCE,
    rehearsal ? "--rehearse" : "--capture-only",
    "--script",
    path.resolve(ROOT, entry.script),
    "--out",
    outDir,
    "--theme",
    theme,
    "--port",
    String(port),
  ];
  if (url != null) args.push("--url", url);
  if (desktopUrl != null) args.push("--desktop-url", desktopUrl);
  if (coreBin != null) args.push("--core-bin", coreBin);
  if (entry.hideCaret) args.push("--hide-caret");
  for (const dim of ["width", "height", "dsf"] as const)
    if (entry[dim] != null) args.push(`--${dim}`, String(entry[dim]));
  const proc = spawn(process.execPath, args, { stdio: ["ignore", "pipe", "pipe"] });
  for (const input of [proc.stdout, proc.stderr])
    createInterface({ input }).on("line", (line) =>
      console.log(`${entry.id} [${theme}] ${line}`),
    );
  const [code] = (await once(proc, "close")) as [number | null];
  if (code !== 0) throw new Error(`the ${theme} capture exited with code ${code}`);
};

const produceVideo = async (
  entry: Entry,
  port: number,
  compositor: string,
  opts: Options,
): Promise<void> => {
  const p = paths(entry);
  const rendered = (theme: Theme): string =>
    path.join(p.captureDir(theme), "video.mp4");
  await eachTheme(entry, port, async (theme, port) => {
    const captureDir = p.captureDir(theme);
    await capture({ ...opts, entry, theme, port, outDir: captureDir });
    await runRender({
      compositor,
      timeline: await loadTimeline(captureDir),
      captureDir,
      outputLocation: rendered(theme),
      target: entry.target,
      draft: opts.draft,
    });
    if (!opts.keepFrames)
      await rm(path.join(captureDir, "frames"), { recursive: true, force: true });
  });
  // Upload takes the pair as it is, so a failed theme must leave the old pair whole.
  await mkdir(path.dirname(p.video("light")), { recursive: true });
  for (const theme of THEMES) {
    await rename(rendered(theme), p.video(theme));
    console.log(`${entry.id} [${theme}] wrote ${path.relative(ROOT, p.video(theme))}`);
  }
};

const produceStills = async (
  entry: Entry,
  regionsPath: string,
  port: number,
  opts: Options,
): Promise<void> => {
  const p = paths(entry);
  const dir = (theme: Theme): string => path.join(p.captureDir(theme), "stills");
  await rm(p.stills, { recursive: true, force: true });
  await eachTheme(entry, port, async (theme, port) => {
    await rm(dir(theme), { recursive: true, force: true });
    await capture({ ...opts, entry, theme, port, outDir: p.captureDir(theme) });
  });
  const stills: Record<string, Buffer> = {};
  const regions: string[] = [];
  for (const theme of THEMES) {
    for (const file of await readdir(dir(theme)))
      if (file.endsWith(".webp"))
        stills[`${path.basename(file, ".webp")}-${theme}.webp`] = await readFile(
          path.join(dir(theme), file),
        );
    regions.push(await readFile(path.join(dir(theme), "regions.json"), "utf8"));
  }
  if (regions[0] !== regions[1])
    throw new Error("the light and dark stills have different regions");
  const version = versionOf(stills);
  await mkdir(path.join(p.stills, version), { recursive: true });
  for (const [file, data] of Object.entries(stills))
    await writeFile(path.join(p.stills, version, file), data);
  const regionsFile = path.resolve(ROOT, regionsPath);
  await mkdir(path.dirname(regionsFile), { recursive: true });
  await writeFile(
    regionsFile,
    `${JSON.stringify({ version, ...JSON.parse(regions[0]) }, null, 2)}\n`,
  );
  console.log(`${entry.id}: wrote ${path.relative(ROOT, p.stills)} and ${regionsPath}`);
};

const produceEntry = async (
  entry: Entry,
  port: number,
  compositor: string,
  opts: Options,
): Promise<void> => {
  if (entry.stills == null) await produceVideo(entry, port, compositor, opts);
  else await produceStills(entry, entry.stills.regions, port, opts);
  const stamp: Stamp = {
    hash: await entryHash(entry, opts.draft, ROOT),
    draft: opts.draft,
    producedAt: new Date().toISOString(),
  };
  await writeFile(stampFile(entry.id), JSON.stringify(stamp, null, 2));
};

const main = async (): Promise<void> => {
  const { values, positionals } = parseArgs({
    allowPositionals: true,
    options: {
      draft: { type: "boolean", default: false },
      rehearse: { type: "boolean", default: false },
      out: { type: "string" },
      force: { type: "boolean", default: false },
      "keep-frames": { type: "boolean", default: false },
      list: { type: "boolean", default: false },
      exact: { type: "boolean", default: false },
      url: { type: "string" },
      "desktop-url": { type: "string" },
      "core-bin": { type: "string" },
      port: { type: "string" },
      jobs: { type: "string" },
      help: { type: "boolean", default: false },
    },
  });
  if (values.help) {
    console.log(usage);
    return;
  }
  const entries = await select(positionals[0], values.exact);
  if (values.list) {
    for (const e of entries) console.log(`${e.id}  (${e.script})`);
    return;
  }

  const opts: Options = {
    url: values.url,
    desktopUrl: values["desktop-url"],
    draft: values.draft,
    keepFrames: values["keep-frames"],
    coreBin: values["core-bin"],
  };
  const slots = {
    jobs: parsePositive("--jobs", values.jobs ?? "1"),
    port: values.port != null ? parsePositive("--port", values.port) : STUDIO_PORT,
  };
  const finish = (summary: string, failed: string[]): void => {
    const failures = failed.length > 0 ? `:\n  ${failed.join("\n  ")}` : "";
    console.log(`\n${summary}, ${failed.length} failed${failures}`);
    if (failed.length > 0) process.exit(1);
  };

  if (values.out != null && !values.rehearse)
    throw new Error("--out works only with --rehearse");
  if (values.rehearse) {
    const out = path.resolve(values.out ?? OUT_ROOT);
    const { finished, failed } = await schedule(entries, slots, async (entry, port) => {
      const outDir = path.join(out, entry.id, "rehearsal");
      await capture({ ...opts, entry, theme: "light", port, outDir, rehearsal: true });
    });
    await mkdir(out, { recursive: true });
    await writeFile(
      path.join(out, "rehearsal.json"),
      JSON.stringify({ played: finished, failed }, null, 2),
    );
    finish(`${finished.length} played`, failed);
    return;
  }

  const stale: Entry[] = [];
  for (const entry of entries) {
    const p = paths(entry);
    const hash = await entryHash(entry, values.draft, ROOT);
    const stamp = await readStamp(entry.id);
    const present =
      entry.stills != null
        ? existsSync(p.stills) && existsSync(path.resolve(ROOT, entry.stills.regions))
        : THEMES.every((theme) => existsSync(p.video(theme)));
    if (stamp?.hash === hash && present && !values.force)
      console.log(`${entry.id}: unchanged, skipping`);
    else stale.push(entry);
  }
  const skipped = entries.length - stale.length;
  if (stale.length === 0) {
    finish(`0 produced, ${skipped} skipped`, []);
    return;
  }
  const { finished, failed } = await withCompositor(
    async (compositor) =>
      await schedule(
        stale,
        slots,
        async (entry, port) => await produceEntry(entry, port, compositor, opts),
      ),
  );
  finish(`${finished.length} produced, ${skipped} skipped`, failed);
};

run(main);
