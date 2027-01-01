// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Records the size of each image URL given, or measures every recorded image again when
// given none, into sizes.json.

import { readFile, writeFile } from "node:fs/promises";

import { inferRemoteSize } from "astro/assets/utils";

const FILE = new URL("sizes.json", import.meta.url);

type Sizes = Record<string, { width: number; height: number }>;

const recorded = JSON.parse(await readFile(FILE, "utf8")) as Sizes;
const args = process.argv.slice(2);
const urls = args.length > 0 ? args : Object.keys(recorded);
const results = await Promise.allSettled(
  urls.map(async (url) => await inferRemoteSize(url)),
);
const failed: string[] = [];
for (const [i, result] of results.entries()) {
  const url = urls[i];
  if (result.status === "rejected") {
    failed.push(url);
    continue;
  }
  const { width, height } = result.value;
  const old = recorded[url];
  if (old?.width !== width || old?.height !== height)
    console.log(`${url}: ${width}x${height}`);
  recorded[url] = { width, height };
}
// Code point order, as Studio's upload writes it.
const sorted = Object.fromEntries(
  Object.entries(recorded).sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)),
);
await writeFile(FILE, `${JSON.stringify(sorted, null, 2)}\n`);
if (failed.length > 0) {
  console.error(`could not measure, run again:\n  ${failed.join("\n  ")}`);
  process.exitCode = 1;
}
