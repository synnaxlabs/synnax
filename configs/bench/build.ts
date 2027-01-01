// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";

const ROOT = path.resolve(import.meta.dirname, "..", "..");

const exec = (command: string, args: string[], cwd: string): void =>
  void execFileSync(command, args, { cwd, stdio: ["ignore", "ignore", "inherit"] });

// When pnpm runs the bench, npm_execpath names the pnpm program, which starts with no
// shell. On Windows, the pnpm on the PATH is a .cmd file that needs a shell, and
// cmd.exe reads the ^ of a turbo filter as an escape.
const PNPM = process.env.npm_execpath ?? "pnpm";

const pnpm = (args: string[], cwd: string): void =>
  /\.[cm]?js$/.test(PNPM)
    ? exec(process.execPath, [PNPM, ...args], cwd)
    : exec(PNPM, args, cwd);

/** What Vite builds from a checkout of the repository. */
export interface Target {
  /** The folder of the package, such as `console`. */
  name: string;
  /** More arguments of `vite build`. */
  args?: string[];
  /** Changes the checkout of a commit before its build. */
  prepare?: (checkout: string) => void;
}

const build = ({ name, args = [] }: Target, checkout: string, out: string): void => {
  const cache = `--cache-dir=${path.join(ROOT, ".turbo", "cache")}`;
  const filter = `--filter=@synnaxlabs/${name}^...`;
  pnpm(["exec", "turbo", "run", "build", filter, cache], checkout);
  pnpm(
    ["exec", "vite", "build", ...args, "--outDir", out, "--emptyOutDir"],
    path.join(checkout, name),
  );
};

/**
 * Builds this checkout.
 * @returns the folder of the build, which is `out`.
 */
export const buildHead = (target: Target, out: string): string => {
  build(target, ROOT, out);
  return out;
};

/** @returns the SHA of the commit that a branch, a tag, or a SHA names. */
export const resolveCommit = (ref: string): string =>
  execFileSync("git", ["rev-parse", "--verify", `${ref}^{commit}`], {
    cwd: ROOT,
    encoding: "utf8",
  }).trim();

/**
 * Builds a commit in a worktree of its own, unless `out` already holds the build.
 * @returns the folder of the build, which is `out`.
 */
export const buildCommit = (target: Target, sha: string, out: string): string => {
  if (fs.existsSync(path.join(out, "index.html"))) return out;
  const src = `${out}-src`;
  const remove = ["worktree", "remove", "--force", src];
  // A build that died leaves its worktree, and git will not add one over it.
  if (fs.existsSync(src)) exec("git", remove, ROOT);
  exec("git", ["worktree", "add", "--detach", "--force", src, sha], ROOT);
  try {
    target.prepare?.(src);
    pnpm(["install", "--frozen-lockfile", "--prefer-offline"], src);
    build(target, src, out);
  } finally {
    exec("git", remove, ROOT);
  }
  return out;
};
