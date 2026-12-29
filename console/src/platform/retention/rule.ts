// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { label, retention } from "@synnaxlabs/client";
import { compare, TimeSpan, uuid } from "@synnaxlabs/x";
import pluralize from "pluralize";

import { SavedData } from "@/platform/saved-data";

export const ANY_RANGE = "any";

/** An exception of a rule: data in ranges that it keeps longer. */
export interface Exception {
  id: string;
  /** Any range, or those with a label. Absent until the user picks. */
  ranges?: typeof ANY_RANGE | label.Key;
  /** Absent for forever. */
  keep?: TimeSpan;
}

/** A rule as the editor holds it. */
export interface Draft {
  /** Absent for forever. */
  keep?: TimeSpan;
  exceptions: Exception[];
}

export const createException = (exception: Omit<Exception, "id">): Exception => ({
  id: uuid.create(),
  ...exception,
});

/** What the editor offers when no rule applies: only ranges keep old data. */
export const DEFAULT_DRAFT: Draft = {
  keep: TimeSpan.days(30),
  exceptions: [{ id: ANY_RANGE, ranges: ANY_RANGE }],
};

/** @returns the draft of a stored rule. Its exceptions get the same IDs each time. */
export const draftOf = ({ keep, keepLonger }: retention.Rule): Draft => ({
  keep,
  exceptions: keepLonger.map(({ label = ANY_RANGE, keep }) => ({
    id: label,
    ranges: label,
    keep,
  })),
});

/** What the Core stores for a draft. */
export interface Times extends Pick<retention.Rule, "keep" | "keepLonger"> {}

/** @returns what to store. Leaves out an exception whose ranges are not picked. */
export const timesOf = ({ keep, exceptions }: Draft): Times => ({
  keep,
  keepLonger: exceptions.flatMap(({ ranges, keep }) => {
    if (ranges == null) return [];
    return [ranges === ANY_RANGE ? { keep } : { label: ranges, keep }];
  }),
});

/** Tells two drafts apart by what they store. */
export const hash = (draft: Draft): string => {
  const { keep, keepLonger } = timesOf(draft);
  return [{ keep }, ...keepLonger]
    .map(({ keep, ...rest }) => ({ ...rest, keep: keep?.hash() }))
    .map((entry) => JSON.stringify(entry))
    .join();
};

/** @returns the time in nanoseconds, where an absent one is forever. */
const spanOf = (keep?: TimeSpan): number =>
  keep == null ? Number.MAX_VALUE : Number(keep.valueOf());

const LONGEST_FIRST = compare.reverse(
  compare.by<Exception, number>(({ keep }) => spanOf(keep), compare.numbers),
);

const BY_START = compare.by<SavedData.Piece, number>(
  ({ start }) => start,
  compare.numbers,
);

export interface LabeledRange extends SavedData.DrawnRange {
  labels: label.Key[];
}

const matches = ({ ranges }: Exception, { labels }: LabeledRange): boolean =>
  ranges != null && (ranges === ANY_RANGE || labels.includes(ranges));

/** @returns the exceptions that keep data longer than the rule, the longest first. */
export const longerIn = ({ keep, exceptions }: Draft): Exception[] =>
  exceptions.filter((e) => spanOf(e.keep) > spanOf(keep)).sort(LONGEST_FIRST);

/** @returns the exception that keeps the range the longest. */
export const keeperOf = (draft: Draft, range: LabeledRange): Exception | undefined =>
  longerIn(draft).find((exception) => matches(exception, range));

/**
 * What a rule does to a stretch of data: it goes, it is newer than the rule deletes, or
 * the exception with the ID keeps it.
 */
export type Fate = "goes" | "newer" | Exception["id"];

/** Splits the stored time by what the rule does to it at a time, in order of time. */
export const split = (
  draft: Draft,
  at: number,
  stored: SavedData.View,
  ranges: LabeledRange[],
): SavedData.Piece[] => {
  const limitOf = (keep?: TimeSpan): number =>
    Math.min(Math.max(at - spanOf(keep), stored.start), stored.end);
  const limit = limitOf(draft.keep);
  const pieces: SavedData.Piece[] = [];
  const add = (kind: Fate, views: SavedData.View[]): void =>
    views.forEach((view) => pieces.push({ ...view, kind }));
  if (stored.end > limit) add("newer", [{ start: limit, end: stored.end }]);
  let taken: SavedData.View[] = [];
  longerIn(draft).forEach((exception) => {
    const window = { start: limitOf(exception.keep), end: limit };
    const held = ranges
      .filter((range) => matches(exception, range))
      .map(({ timeRange }) => SavedData.clamp(SavedData.viewOf(timeRange), window))
      .filter(({ start, end }) => end > start);
    add(exception.id, SavedData.without(held, taken));
    taken = SavedData.union([...taken, ...held]);
  });
  add("goes", SavedData.without([{ start: stored.start, end: limit }], taken));
  return pieces.sort(BY_START);
};

/** @returns the parts of the pieces in the view. The pieces are in order of time. */
export const inside = (
  pieces: SavedData.Piece[],
  { start, end }: SavedData.View,
): SavedData.Piece[] => {
  let [low, high] = [0, pieces.length];
  while (low < high) {
    const middle = Math.floor((low + high) / 2);
    if (pieces[middle].end > start) high = middle;
    else low = middle + 1;
  }
  const parts: SavedData.Piece[] = [];
  for (let i = low; i < pieces.length && pieces[i].start < end; i++)
    parts.push({ ...pieces[i], ...SavedData.clamp(pieces[i], { start, end }) });
  return parts;
};

/** @returns the ranges that hold data only the exception keeps. */
export const keptBy = (
  exception: Exception,
  ranges: LabeledRange[],
  pieces: SavedData.Piece[],
): LabeledRange[] =>
  ranges.filter(
    (range) =>
      matches(exception, range) &&
      inside(pieces, SavedData.viewOf(range.timeRange)).some(
        ({ kind }) => kind === exception.id,
      ),
  );

/** @returns what the rule does to the range, or to the part of it that goes. */
export const fateOf = (
  draft: Draft,
  range: LabeledRange,
  pieces: SavedData.Piece[],
): Fate => {
  const parts = inside(pieces, SavedData.viewOf(range.timeRange));
  if (parts.some(({ kind }) => kind === "goes")) return "goes";
  return keeperOf(draft, range)?.id ?? "newer";
};

const UNITS = [
  { name: "year", size: TimeSpan.days(365) },
  { name: "day", size: TimeSpan.DAY },
  { name: "hour", size: TimeSpan.HOUR },
].map(({ name, size }) => ({ name, size: spanOf(size) }));

/** Names a time in the longest unit that divides it: "30 days", "2 years". */
export const nameKeep = (keep: TimeSpan): string => {
  const span = spanOf(keep);
  const { name, size } =
    UNITS.find(({ size }) => span % size === 0) ?? UNITS[UNITS.length - 1];
  const count = Math.round((span / size) * 10) / 10;
  return pluralize(name, count, true);
};

const BARE_NUMBER = /^\s*\d+(\.\d+)?\s*$/;

/** The shortest time that a rule can keep data. */
export const MIN_KEEP = TimeSpan.HOUR;

/**
 * Reads "45 days", "6 months", "2y", or "45" for days. Null for any other text. The
 * time can be under {@link MIN_KEEP}.
 */
export const parseKeep = (text: string): TimeSpan | null => {
  const keep = TimeSpan.parse(BARE_NUMBER.test(text) ? `${text.trim()} days` : text);
  return keep?.greaterThan(TimeSpan.MAX) === true ? null : keep;
};
