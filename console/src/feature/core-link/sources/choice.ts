// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, link } from "@synnaxlabs/client";
import { type Aggregation, DataType } from "@synnaxlabs/x";

import { Channel } from "@/platform/channel";

/** What a copy holds for each group of samples. */
export interface Reduction {
  /** How many samples each group has. */
  every: number;
  /** What stands for the samples of a group. */
  aggregation: Aggregation;
}

/** What a copy takes of a channel: a reduction of its samples, or nothing. */
export type Choice = Reduction | "none";

/** The most samples that a group can have. */
export const MAX_EVERY = 2 ** 32 - 1;

export const EVERY_SAMPLE: Reduction = { every: 1, aggregation: "decimate" };

/** What stands for a group, before "of" and the number of its samples. */
export const NAMES: Record<Aggregation, string> = {
  decimate: "1",
  average: "Average",
  min_max: "Min/max",
};

/** @returns the choice as a person reads it, such as "1 of 10". */
export const nameChoice = (choice: Choice): string => {
  if (choice === "none") return "Do not copy";
  const { every, aggregation } = choice;
  if (every === 1) return "Every sample";
  return `${NAMES[aggregation]} of ${every.toLocaleString()}`;
};

/**
 * @returns the aggregations that the channel has a value for, or each of them for what
 * holds channels.
 */
export const aggregationsOf = (channel?: channel.Channel): Aggregation[] => {
  if (channel == null) return ["decimate", "average", "min_max"];
  if (!channel.dataType.isNumeric) return ["decimate"];
  return channel.dataType.equals(DataType.BOOLEAN)
    ? ["decimate", "min_max"]
    : ["decimate", "average", "min_max"];
};

/**
 * @returns the reduction that the Core takes. The two extremes take the place of two
 * samples, so they need an even number of samples above 2.
 */
export const reductionOf = (every: number, aggregation: Aggregation): Reduction => {
  if (every === 1) return EVERY_SAMPLE;
  if (aggregation !== "min_max") return { every, aggregation };
  const even = Math.min(every + (every % 2), MAX_EVERY - 1);
  return { every: Math.max(4, even), aggregation };
};

/** The key of the line that stands for the whole Core. */
export const CORE = "core";

/** @returns the key of the line of an item, or of the whole Core without one. */
export const keyOf = (item?: link.copy.Item): string => {
  if (item == null) return CORE;
  switch (item.type) {
    case "project":
      return `project/${item.project}`;
    case "group":
      return Channel.branchKey(item.group);
    case "channel":
      return Channel.leafKey(item.channel);
  }
};

const itemOf = (key: string): link.copy.Item | undefined => {
  if (key === CORE) return undefined;
  const at = key.indexOf("/");
  const id = key.slice(at + 1);
  switch (key.slice(0, at)) {
    case "project":
      return { type: "project", project: id };
    case "folder":
      return { type: "group", group: id };
    case "channel":
      return { type: "channel", channel: Number(id) };
    default:
      throw new Error(`no item has the key ${key}`);
  }
};

/** @returns the choices that the sources hold, by the key of the line. */
export const choicesOf = (sources: readonly link.copy.Source[]): Map<string, Choice> =>
  new Map(
    sources.map(({ item, every, aggregation, excluded }) => [
      keyOf(item),
      excluded ? "none" : { every, aggregation },
    ]),
  );

/** Leaves the channels out of what the sources copy. */
export const exclude = (
  sources: readonly link.copy.Source[],
  channels: readonly channel.Key[],
): link.copy.Source[] =>
  channels.reduce<link.copy.Source[]>(
    (next, channel) => setChoice(next, keyOf({ type: "channel", channel }), "none"),
    [...sources],
  );

/**
 * Gives a line its own choice, or takes it away with null. The line then follows the
 * nearest line above it that has one.
 */
export const setChoice = (
  sources: readonly link.copy.Source[],
  key: string,
  choice: Choice | null,
): link.copy.Source[] => {
  const at = sources.findIndex(({ item }) => keyOf(item) === key);
  if (choice === null) return sources.filter((_, i) => i !== at);
  const item = itemOf(key);
  const next: link.copy.Source = {
    ...(item != null && { item }),
    ...(choice === "none" ? EVERY_SAMPLE : choice),
    excluded: choice === "none",
  };
  return at < 0 ? [...sources, next] : sources.with(at, next);
};
