// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, group, link, project } from "@synnaxlabs/client";
import { compare } from "@synnaxlabs/x";
import pluralize from "pluralize";

import {
  aggregationsOf,
  type Choice,
  choicesOf,
  CORE,
  keyOf,
  type Reduction,
} from "@/feature/core-link/sources/choice";
import { Channel } from "@/platform/channel";

/** Reports whether the channel is no copy from another Core. */
export const isMadeHere = ({ origin }: channel.Channel, clusterKey: string): boolean =>
  origin == null || origin.core === clusterKey;

/** The names of projects, by key. */
type Projects = ReadonlyMap<project.Key, string>;

const NO_NAMES: ReadonlyMap<string, string> = new Map();

// The Core finds the folder of its own metrics by this path, and copies none of them.
const METRICS_FOLDER = "Metrics";

/**
 * Puts the channels in the tree that a choice follows: the Core, its projects, their
 * folders, and the channels. What is in no project comes after the projects. It leaves
 * out the metrics of the Core. A project with no known name keeps its line.
 */
export const build = (
  channels: readonly channel.Channel[],
  folders: readonly group.Group[],
  projects: Projects,
): Channel.Branch => {
  const byKey = new Map(folders.map((f) => [f.key, f]));
  const holderOf = ({ parent }: group.Group): project.Key | undefined => {
    if (parent?.type === "project") return parent.key;
    const holder = parent?.type === "group" ? byKey.get(parent.key) : undefined;
    return holder == null ? undefined : holderOf(holder);
  };
  const channelsIn = Map.groupBy(channels, (ch) => ch.project);
  const foldersIn = Map.groupBy(folders, holderOf);
  const treeOf = (key?: project.Key): Channel.Branch =>
    Channel.build(channelsIn.get(key) ?? [], foldersIn.get(key) ?? [], NO_NAMES);
  const rest = treeOf();
  const named = [...channelsIn.keys()]
    .filter((key) => key != null)
    .map((key) => [key, projects.get(key) ?? "Project"] as const)
    .toSorted(([, a], [, b]) => compare.natural(a, b))
    .map(([project, name]) => ({
      ...treeOf(project),
      key: keyOf({ type: "project", project }),
      name,
      path: name,
    }));
  return {
    ...rest,
    key: CORE,
    name: "All channels",
    branches: [
      ...named,
      ...rest.branches.filter(({ name }) => name !== METRICS_FOLDER),
    ],
  };
};

/** What one line of the tree shows. */
export interface Line {
  key: string;
  name: string;
  /** The channel of the line, or undefined on what holds channels. */
  channel?: channel.Channel;
  /** The choice of the line, or else of the nearest line above that has one. */
  choice: Choice;
  /** Whether the line has its own choice. */
  isOwn: boolean;
  /** The name of the line that holds this one. Absent for the whole Core. */
  holder?: string;
  total: number;
  copied: number;
  /** How many channels are copied with fewer samples, by how: "at 1 of 10". */
  thinned: ReadonlyMap<string, number>;
}

/**
 * @returns what a channel gets from the choice of a line above it: the first sample of
 * each group when it has no value of the kind that the line asks for.
 */
const follow = (choice: Choice, channel: channel.Channel): Choice =>
  choice === "none" || aggregationsOf(channel).includes(choice.aggregation)
    ? choice
    : { ...choice, aggregation: "decimate" };

/** Says how a line is copied with fewer samples, such as "as averages of 10". */
const sayHow = ({ every, aggregation }: Reduction): string => {
  const samples = every.toLocaleString();
  switch (aggregation) {
    case "decimate":
      return `at 1 of ${samples}`;
    case "average":
      return `as averages of ${samples}`;
    case "min_max":
      return `as min/max of ${samples}`;
  }
};

/** @returns the line of the branch and of each branch and leaf in it, by key. */
export const toLines = (
  root: Channel.Branch,
  sources: readonly link.copy.Source[],
): Map<string, Line> => {
  const choices = choicesOf(sources);
  const lines = new Map<string, Line>();
  const visit = (
    node: Channel.Branch | Channel.Leaf,
    above: Choice,
    holder?: string,
  ): Line => {
    const { key, name } = node;
    const own = choices.get(key);
    const choice = own ?? above;
    const base = { key, name, choice, isOwn: own != null, holder };
    if ("channel" in node) {
      const choice = own ?? follow(above, node.channel);
      const line: Line = {
        ...base,
        choice,
        channel: node.channel,
        total: 1,
        copied: choice === "none" ? 0 : 1,
        thinned: new Map(
          choice === "none" || choice.every === 1 ? [] : [[sayHow(choice), 1]],
        ),
      };
      lines.set(key, line);
      return line;
    }
    const thinned = new Map<string, number>();
    const line = { ...base, total: 0, copied: 0, thinned };
    lines.set(key, line);
    [...node.branches, ...node.leaves].forEach((child) => {
      const held = visit(child, choice, name);
      line.total += held.total;
      line.copied += held.copied;
      held.thinned.forEach((n, how) => thinned.set(how, (thinned.get(how) ?? 0) + n));
    });
    return line;
  };
  visit(root, "none");
  return lines;
};

/** @returns the sources whose item is in no line, such as a deleted folder. */
export const unlistedOf = (
  lines: ReadonlyMap<string, Line>,
  sources: readonly link.copy.Source[],
): link.copy.Source[] => sources.filter(({ item }) => !lines.has(keyOf(item)));

/**
 * Says how much of a line is copied, such as "212 of 240 channels, 30 of them at 1 of
 * 10".
 */
export const summarize = ({ total, copied, thinned }: Line): string => {
  const all = pluralize("channel", total);
  const count =
    copied === total
      ? `${total.toLocaleString()} ${all}`
      : `${copied.toLocaleString()} of ${total.toLocaleString()} ${all}`;
  if (thinned.size === 0) return count;
  const few = [...thinned.values()].reduce((a, b) => a + b, 0);
  const how = thinned.size === 1 ? thinned.keys().next().value! : "with fewer samples";
  return few === copied
    ? `${count} ${how}`
    : `${count}, ${few.toLocaleString()} of them ${how}`;
};
