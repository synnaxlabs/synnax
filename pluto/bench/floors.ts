// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import fs from "node:fs";
import path from "node:path";

import type { Floors } from "./stats";

/** What the A/A check of a floor ran on. A floor narrows as the passes grow. */
export interface FloorKey {
  host: string;
  browser: string;
  /** The name of the renderer, such as gpu or software. */
  renderer: string;
  /**
   * The renderer string of Pluto's WebGL2 context. A host with two GPUs has a floor of
   * each.
   */
  glRenderer: string;
  /** The pairs of passes of each case. */
  pairs: number;
  /**
   * The version of the input the bench drives and the measures it takes. A floor of
   * another version does not judge this one.
   */
  version: number;
}

/** The floors of one case, from one A/A check. */
interface CaseFloors {
  date: string;
  /** The noise floor of each measure. */
  floors: Record<string, number>;
}

interface FloorRecord extends FloorKey {
  cases: Record<string, CaseFloors>;
}

const keyOf = ({
  host,
  browser,
  renderer,
  glRenderer,
  pairs,
  version,
}: FloorKey): string =>
  `${host}|${browser}|${renderer}|${glRenderer}|${pairs}|v${version}`;

// JSON writes an infinite floor as null, and a record holds no other null, so a null
// reads back as an infinite floor.
const readRecords = (file: string): Record<string, FloorRecord> =>
  fs.existsSync(file)
    ? JSON.parse(fs.readFileSync(file, "utf8"), (_, v: unknown) => v ?? Infinity)
    : {};

/** @returns the floors in the file for the key, keyed by case, then by measure. */
export const readFloors = (file: string, key: FloorKey): Floors =>
  Object.fromEntries(
    Object.entries(readRecords(file)[keyOf(key)]?.cases ?? {}).map(
      ([c, { floors }]) => [c, floors],
    ),
  );

/**
 * Writes the floors of the cases that an A/A check measured, and keeps the floors of
 * every other case.
 */
export const writeFloors = (
  file: string,
  key: FloorKey,
  floors: Floors,
  date: Date,
): void => {
  const records = readRecords(file);
  const cases = { ...records[keyOf(key)]?.cases };
  for (const [c, measures] of Object.entries(floors))
    cases[c] = { date: date.toISOString(), floors: measures };
  records[keyOf(key)] = { ...key, cases };
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, JSON.stringify(records, null, 2));
};
