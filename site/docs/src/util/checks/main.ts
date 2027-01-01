// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Crawls every page of the static check build in dist/ and runs each registered check
// over the results. Set DOCS_URL to check an already-running server instead.
//
// usage: check-site [check ...] [--route prefix ...] [--strict]
//   pnpm check-site:build                          build dist/ for checking
//   pnpm check-site                                all checks, all pages
//   pnpm check-site links media                    only the named checks
//   pnpm check-site --route /reference/hardware    only routes under the prefix
//   pnpm check-site --strict                       fail on a broken external link

import { image } from "@synnaxlabs/site-common/image";
import { normalizeRoute } from "@synnaxlabs/site-common/util/route";
import { map } from "@synnaxlabs/x";
import { preview } from "astro";
import { inferRemoteSize } from "astro/assets/utils";
import fs from "fs";
import { styleText } from "util";

import { warning } from "@/util/checks/annotation";
import { type Check, type Context, heading, type Source } from "@/util/checks/check";
import { clients } from "@/util/checks/clients";
import { crawlPages, enumerateRoutes } from "@/util/checks/crawl";
import { createFetcher } from "@/util/checks/fetch";
import { links } from "@/util/checks/links";
import { media } from "@/util/checks/media";
import { nav } from "@/util/checks/nav";
import { notes } from "@/util/checks/notes";
import { sizes } from "@/util/checks/sizes";
import { tabs } from "@/util/checks/tabs";

const PORT = 4399;
// A trailing slash would defeat the fetcher's prefix-matched localhost bypass.
const EXTERNAL = process.env.DOCS_URL?.replace(/\/+$/, "");
// Set on a GitHub Actions runner, where a warning becomes an annotation.
const WORKSPACE = process.env.GITHUB_WORKSPACE;

const names: string[] = [];
const prefixes: string[] = [];
let strict = false;
const argv = process.argv.slice(2);
for (let i = 0; i < argv.length; i++)
  if (argv[i] === "--route") {
    const prefix = argv[i + 1];
    if (prefix == null) {
      console.error("--route requires a prefix, e.g. --route /reference/hardware");
      process.exit(1);
    }
    prefixes.push(prefix);
    i++;
  } else if (argv[i] === "--strict") strict = true;
  else if (argv[i].startsWith("--")) {
    console.error(`unknown flag ${argv[i]}`);
    console.error("usage: check-site [check ...] [--route prefix ...] [--strict]");
    process.exit(1);
  } else names.push(argv[i]);

const fullCrawl = prefixes.length === 0;
const ALL: Check[] = [
  tabs(fullCrawl),
  links(fullCrawl, strict),
  media(fullCrawl),
  notes(fullCrawl),
  nav(fullCrawl),
  sizes(image.RECORDED, inferRemoteSize, (message) => warnUnverified(message)),
  // Last, so its many warnings never push the link warnings out of view.
  clients(),
];
const unknown = names.filter((name) => ALL.every((check) => check.name !== name));
if (unknown.length > 0) {
  const valid = ALL.map((check) => check.name).join(", ");
  console.error(`unknown checks: ${unknown.join(", ")} (valid: ${valid})`);
  process.exit(1);
}
const CHECKS =
  names.length === 0 ? ALL : ALL.filter((check) => names.includes(check.name));

let routes = enumerateRoutes();
if (prefixes.length > 0) {
  routes = routes.filter((route) => prefixes.some((p) => route.startsWith(p)));
  if (routes.length === 0) {
    console.error(`no routes match ${prefixes.join(", ")}`);
    process.exit(1);
  }
}

// Failures stream as they are found; the end of the run prints per-check totals. In a
// terminal each failure first clears any in-place progress line.
const counts = new Map<string, number>();
const record = (check: string, messages: string[]): void => {
  if (messages.length === 0) return;
  map.increment(counts, check, messages.length);
  for (const message of messages) {
    if (process.stdout.isTTY) process.stdout.write("\r\x1b[2K");
    console.error(`${styleText(["red", "bold"], check)} ${message}`);
  }
};

// An outage or bot wall on an outside host proves nothing about the link, so it warns
// instead of failing the run.
const warnUnverified = (message: string): void => {
  if (process.stdout.isTTY) process.stdout.write("\r\x1b[2K");
  console.warn(`${styleText(["yellow", "bold"], "unverified")} ${message}`);
};

// On a runner, the pull request shows a warning at its source line.
const warn = (message: string, at: Source | null): void => {
  if (WORKSPACE != null) console.log(warning(message, at, WORKSPACE));
  else console.warn(`${styleText(["yellow", "bold"], "warning")} ${message}`);
};

// The warnings of each check. They print after the checks, behind their total, because
// GitHub shows only the first 10 warnings of a step.
const warnings = new Map<Check, { message: string; at: Source | null }[]>();

// In-place counter for a finish hook; a newline finishes the line so the next output
// starts fresh. CI logs skip it.
const progressFor =
  (check: string) =>
  (done: number, total: number): void => {
    if (!process.stdout.isTTY) return;
    process.stdout.write(styleText("dim", `\r${check}: checking ${done}/${total}...`));
    if (done === total) process.stdout.write("\n");
  };

let server: Awaited<ReturnType<typeof preview>> | undefined;
try {
  let baseURL = EXTERNAL;
  if (baseURL == null) {
    if (!fs.existsSync("dist")) {
      console.error("no dist/ build found: run pnpm check-site:build first");
      process.exit(1);
    }
    server = await preview({
      root: ".",
      configFile: "astro.check.config.ts",
      server: { port: PORT },
      logLevel: "error",
    });
    baseURL = `http://localhost:${server.port}`;
    console.log(styleText("dim", `serving dist/ at ${baseURL}`));
  }
  let unverified = 0;
  const base: Omit<Context, "warn"> = {
    routes: new Set(routes.map(normalizeRoute)),
    baseURL,
    fetchOk: createFetcher(baseURL, (message) => {
      unverified += 1;
      warnUnverified(message);
    }),
  };
  console.log(styleText("dim", `crawling ${routes.length} routes...`));
  const { pages, failures } = await crawlPages(baseURL, routes);
  record("crawl", failures);
  for (const page of pages)
    for (const check of CHECKS) record(check.name, check.page?.(page) ?? []);
  for (const check of CHECKS) {
    const found: { message: string; at: Source | null }[] = [];
    warnings.set(check, found);
    await check.finish?.(
      { ...base, warn: (message, at) => found.push({ message, at }) },
      (message) => record(check.name, [message]),
      progressFor(check.name),
    );
  }
  if (unverified > 0)
    console.warn(
      styleText("yellow", `${unverified} external links could not be verified`),
    );
  for (const [check, found] of warnings) {
    if (found.length === 0) continue;
    warn(heading(check, found.length), null);
    for (const { message, at } of found) warn(message, at);
  }
  if (counts.size > 0) {
    const totals = [...counts].map(([check, n]) => `${check}: ${n}`).join(", ");
    console.error(styleText(["red", "bold"], `failures — ${totals}`));
    process.exitCode = 1;
  } else {
    const checked = CHECKS.map((check) => check.name).join(", ");
    console.log(styleText("green", `checked ${pages.length} pages: ${checked} passed`));
  }
} catch (e) {
  console.error(e instanceof Error ? e.message : String(e));
  process.exitCode = 1;
} finally {
  await server?.stop();
}
