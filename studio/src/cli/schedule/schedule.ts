// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { errors } from "@synnaxlabs/x";

import { type Theme, THEMES } from "@/cli/common";
import type { Entry } from "@/manifest";

/** alone returns true for an entry that binds a fixed port, so it records alone. */
const alone = (entry: Entry): boolean => entry.port != null || entry.serial === true;

/**
 * eachTheme calls fn for the light and the dark theme of an entry, each with the port
 * of its Core. The themes go at once on two ports from `port` up, or one after the
 * other on one port when the entry binds a fixed port. Both settle before a failure
 * throws, so their ports are free again.
 */
export const eachTheme = async (
  entry: Entry,
  port: number,
  fn: (theme: Theme, port: number) => Promise<void>,
): Promise<void> => {
  if (alone(entry)) {
    for (const theme of THEMES) await fn(theme, port);
    return;
  }
  const results = await Promise.allSettled(
    THEMES.map(async (theme, i) => await fn(theme, port + i)),
  );
  const failures = results.flatMap((result) =>
    result.status === "rejected" ? [errors.fromUnknown(result.reason)] : [],
  );
  if (failures.length > 1) throw new AggregateError(failures, "both themes failed");
  if (failures.length === 1) throw failures[0];
};

export interface ScheduleOptions {
  /** Entries to work on at once. */
  jobs: number;
  /** First port for Cores. Each job takes one port per theme from here up. */
  port: number;
}

export interface ScheduleResult {
  /** Ids of the entries that finished, in the order they did. */
  finished: string[];
  /** Ids of the entries that failed, in the order they did. */
  failed: string[];
}

/**
 * schedule calls fn for every entry with the port it pins, or else the first port of
 * its job. Entries that bind a fixed port go first, one at a time. A failed entry is
 * logged and does not stop the others.
 */
export const schedule = async (
  entries: Entry[],
  { jobs, port }: ScheduleOptions,
  fn: (entry: Entry, port: number) => Promise<void>,
): Promise<ScheduleResult> => {
  const result: ScheduleResult = { finished: [], failed: [] };
  const work = async (queue: Entry[], port: number): Promise<void> => {
    for (let entry = queue.shift(); entry != null; entry = queue.shift())
      try {
        await fn(entry, entry.port ?? port);
        result.finished.push(entry.id);
      } catch (err) {
        console.error(`${entry.id}: FAILED`, err);
        result.failed.push(entry.id);
      }
  };
  await work(entries.filter(alone), port);
  const rest = entries.filter((entry) => !alone(entry));
  await Promise.all(
    Array.from(
      { length: jobs },
      async (_, i) => await work(rest, port + i * THEMES.length),
    ),
  );
  return result;
};
