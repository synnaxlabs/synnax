// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, link } from "@synnaxlabs/client";

import { Channel } from "@/platform/channel";

/** What a copy takes of a channel: one sample of every that many, or nothing. */
export type Choice = number | "none";

/** @returns the choice as a person reads it, such as "1 of 10". */
export const nameChoice = (choice: Choice): string => {
  if (choice === "none") return "Do not copy";
  return choice === 1 ? "Every sample" : `1 of ${choice.toLocaleString()}`;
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
    sources.map(({ item, every, excluded }) => [
      keyOf(item),
      excluded ? "none" : every,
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
    every: choice === "none" ? 1 : choice,
    excluded: choice === "none",
  };
  return at < 0 ? [...sources, next] : sources.with(at, next);
};
