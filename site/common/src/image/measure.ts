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
const measured = await Promise.all(
  urls.map(async (url) => {
    const { width, height } = await inferRemoteSize(url);
    return [url, { width, height }] as const;
  }),
);
for (const [url, size] of measured) {
  const old = recorded[url];
  if (old?.width !== size.width || old?.height !== size.height)
    console.log(`${url}: ${size.width}x${size.height}`);
  recorded[url] = size;
}
const sorted = Object.fromEntries(
  Object.entries(recorded).sort(([a], [b]) => a.localeCompare(b)),
);
await writeFile(FILE, `${JSON.stringify(sorted, null, 2)}\n`);
