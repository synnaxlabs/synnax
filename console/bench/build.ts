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

const CONSOLE = path.resolve(import.meta.dirname, "..");
const ROOT = path.resolve(CONSOLE, "..");
const CACHE = path.join(import.meta.dirname, ".cache");

const exec = (command: string, args: string[], cwd: string): void =>
  void execFileSync(command, args, { cwd, stdio: ["ignore", "ignore", "inherit"] });

const build = (checkout: string, out: string): void => {
  const cache = `--cache-dir=${path.join(ROOT, ".turbo", "cache")}`;
  const filter = "--filter=@synnaxlabs/console^...";
  exec("pnpm", ["exec", "turbo", "run", "build", filter, cache], checkout);
  exec(
    "pnpm",
    ["exec", "vite", "build", "--outDir", out, "--emptyOutDir"],
    path.join(checkout, "console"),
  );
};

/** @returns the folder with the production build of this checkout. */
export const buildHead = (): string => {
  const out = path.join(CACHE, "head");
  build(ROOT, out);
  return out;
};

/** @returns the folder with the production build of a commit, built once. */
export const buildBase = (ref: string): string => {
  const sha = execFileSync("git", ["rev-parse", "--verify", `${ref}^{commit}`], {
    cwd: ROOT,
    encoding: "utf8",
  }).trim();
  const out = path.join(CACHE, sha);
  if (fs.existsSync(path.join(out, "index.html"))) return out;
  const src = path.join(CACHE, `src-${sha}`);
  const remove = ["worktree", "remove", "--force", src];
  // A build that died leaves its worktree, and git does not add one over it.
  if (fs.existsSync(src)) exec("git", remove, ROOT);
  exec("git", ["worktree", "add", "--detach", src, sha], ROOT);
  try {
    exec("pnpm", ["install", "--frozen-lockfile", "--prefer-offline"], src);
    build(src, out);
  } finally {
    exec("git", remove, ROOT);
  }
  return out;
};
