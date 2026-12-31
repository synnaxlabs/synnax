// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link } from "@synnaxlabs/client";
import type { TimeStamp } from "@synnaxlabs/x";

import type { Reading } from "@/feature/core-link/Reader";

export type Readings = Partial<Record<link.Key, Reading>>;

interface Need {
  /** The lower, the more the Core needs a person. */
  rank: number;
  since?: TimeStamp;
}

const NONE: Need = { rank: 2 };

const needOf = ({ problems, error, status }: Reading): Need => {
  // A Core that a person shut down is away too, but that is no problem.
  if (status?.details.state === "disconnected") return { rank: 0, since: status.time };
  if (error != null) return { rank: 0 };
  if (status?.details.state === "other_release") return { rank: 1 };
  if (problems != null && problems.length > 0)
    return { rank: 1, since: problems[0].since };
  return NONE;
};

const compare = (a: Need, b: Need): number => {
  if (a.rank !== b.rank) return a.rank - b.rank;
  if (a.since == null || b.since == null)
    return Number(a.since == null) - Number(b.since == null);
  return Number(a.since.valueOf() - b.since.valueOf());
};

/**
 * Sorts the Cores by how much they need a person: the given first one, those that are
 * away, those with a problem, then the rest in the order they came. The oldest problem
 * comes first.
 */
export const sortByNeed = (
  keys: link.Key[],
  first: link.Key,
  readings: Readings,
): link.Key[] => {
  const needs = new Map(
    keys.map((key) => {
      const reading = readings[key];
      return [key, reading == null ? NONE : needOf(reading)];
    }),
  );
  return keys.toSorted((a, b) => {
    if (a === first || b === first) return Number(b === first) - Number(a === first);
    return compare(needs.get(a) ?? NONE, needs.get(b) ?? NONE);
  });
};

/** Keeps the held order for the keys that are still there, and puts new ones last. */
export const keepOrder = (held: link.Key[], keys: link.Key[]): link.Key[] => [
  ...held.filter((key) => keys.includes(key)),
  ...keys.filter((key) => !held.includes(key)),
];
