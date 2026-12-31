// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";
import { join } from "node:path";

import { describe, expect, it } from "vitest";
import * as z from "zod";

const configZ = z.record(z.string(), z.json());

type Config = z.infer<typeof configZ>;

const read = (name: string): Config =>
  configZ.parse(
    JSON.parse(readFileSync(join(import.meta.dirname, "../src-tauri", name), "utf8")),
  );

/** Merges two configs as the Tauri CLI does, by RFC 7396: null removes a setting. */
const merge = (config: Config, patch: Config): Config => {
  const merged = { ...config };
  for (const [key, value] of Object.entries(patch))
    if (value == null) delete merged[key];
    else {
      const nested = configZ.safeParse(value);
      if (!nested.success) merged[key] = value;
      else merged[key] = merge(configZ.catch({}).parse(merged[key]), nested.data);
    }
  return merged;
};

describe("tauri.desktop.conf.json", () => {
  // The settings hold the name, the upgrade code, and the old folder of the Console. An
  // installer of Synnax Desktop with one of them replaces the Console.
  it.each(["macos", "windows"])(
    "should clear each setting that the Console has only on %s",
    (platform) => {
      const { $schema, ...console } = read(`tauri.${platform}.conf.json`);
      const desktop = read("tauri.desktop.conf.json");
      expect(merge(console, desktop)).toEqual(merge({}, desktop));
    },
  );
});
