// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, label, ranger } from "@synnaxlabs/client";
import { type Channel, Flux, Label, Ranger, Synnax } from "@synnaxlabs/pluto";
import { strings, unique } from "@synnaxlabs/x";

export * from "@/platform/origin/cores";
export * from "@/platform/origin/PrototypeSwitch";
export * from "@/platform/origin/State";
export * from "@/platform/origin/when";

// Stand-in of the prototype for an origin field on ranges and channels. Until then, a
// copied range has a label with one of these keys, and a copied channel sits in the top
// folder with the name of that label.
const PREFIX = "c0de0000-0000-4000-8000-";
const KEYS: label.Key[] = [1, 2, 3].map((i) => PREFIX + String(i).padStart(12, "0"));

/** @returns whether the label says from which Core a range came. */
export const isKey = (key: label.Key): boolean => key.startsWith(PREFIX);

/** @returns the Cores whose data is copied to this one. */
export const useAll = (): label.Label[] =>
  Label.useResultMultiple({ keys: KEYS }).data ?? [];

/** @returns the label of the Core that a range came from, undefined for this Core. */
export const ofRange = ({ labels }: ranger.Range): label.Key | undefined =>
  labels.find(isKey);

/**
 * @returns the name of the Core of each range that shares its name with another one of
 * the ranges, so that people can tell them apart.
 */
export const ofSameNames = (
  ranges: ranger.Range[],
  cores: label.Label[],
): Map<ranger.Key, string> => {
  const counts = new Map<string, number>();
  ranges.forEach(({ name }) => counts.set(name, (counts.get(name) ?? 0) + 1));
  return new Map(
    ranges.flatMap((r): [ranger.Key, string][] => {
      const core = cores.find(({ key }) => key === ofRange(r))?.name;
      return core == null || counts.get(r.name) === 1 ? [] : [[r.key, core]];
    }),
  );
};

const { useResult: useResultPaths } = Flux.createRetrieve<
  { keys: channel.Key[] },
  channel.Channel[]
>({
  name: "channels",
  retrieve: async ({ client, query: { keys } }) =>
    await client.channels.retrieve({ where: { key: { in: keys } }, includePath: true }),
});

const { useResult: useResultAtPaths } = Flux.createRetrieve<
  { paths: string[] },
  channel.Channel[]
>({
  name: "channels",
  retrieve: async ({ client, query: { paths } }) =>
    await client.channels.retrieve({
      where: { path: { in: paths } },
      includePath: true,
    }),
});

const SEPARATOR = ".";

const topOf = (path: string): string => path.split(SEPARATOR)[0];

const restOf = (path: string): string => path.slice(topOf(path).length + 1);

export interface PlotOrigins {
  /** The names of the Cores that the ranges of the plot came from, in order. */
  cores: string[];
  /** The name of the Core of each range, for the ranges that came from another Core. */
  ofRange: Map<ranger.Key, string>;
  /** The name of the Core of each range that shares its name with another range. */
  ofSameName: Map<ranger.Key, string>;
}

/** @returns the Cores that the ranges came from. */
export const useOfRanges = (keys: ranger.Key[]): PlotOrigins => {
  const { data: ranges = [] } = Ranger.useResultMultiple(
    keys.length === 0 ? null : { keys },
  );
  const all = useAll();
  const names = new Map(all.map(({ key, name }) => [key, name]));
  const byRange = new Map<ranger.Key, string>();
  ranges.forEach((r) => {
    const name = names.get(ofRange(r) ?? "");
    if (name != null) byRange.set(r.key, name);
  });
  return {
    cores: unique.unique([...byRange.values()]),
    ofRange: byRange,
    ofSameName: ofSameNames(ranges, all),
  };
};

export interface ChannelOrigin {
  /** The name of the Core. */
  core: string;
  /** The path of the channel on that Core. */
  path: string;
}

const useNames = (): string[] => useAll().map(({ name }) => name);

/** @returns the Core of each channel that came from another Core. */
export const useOfChannels = (keys: channel.Key[]): Map<channel.Key, ChannelOrigin> => {
  const names = useNames();
  const { data = [] } = useResultPaths(
    keys.length === 0 || names.length === 0 ? null : { keys },
  );
  return new Map(
    data.flatMap(({ key, path }): [channel.Key, ChannelOrigin][] =>
      path != null && names.includes(topOf(path))
        ? [[key, { core: topOf(path), path: restOf(path) }]]
        : [],
    ),
  );
};

/**
 * @returns what joins the channels at one path of the Cores into one line of a channel
 * list, such as `Engine, on Engine stand 1 and Engine stand 2`.
 */
export const pathGrouping = (cores: string[]): Channel.Grouping => ({
  of: ({ path }) =>
    path != null && cores.includes(topOf(path)) ? restOf(path) : undefined,
  detail: (channels) => {
    const [{ name, path = name }] = channels;
    const folder = restOf(path).slice(0, -name.length - 1);
    const on = strings.naturalLanguageJoin(
      cores
        .filter((core) => channels.some((ch) => topOf(ch.path ?? "") === core))
        .toSorted(),
    );
    return folder === "" ? `on ${on}` : `${folder}, on ${on}`;
  },
});

const join = ({ core, path }: ChannelOrigin): string => [core, path].join(SEPARATOR);

export interface Absent extends ChannelOrigin {
  /** The key of the channel, or undefined when the Core has no channel at the path. */
  key?: channel.Key;
}

/**
 * @returns each path that one of the channels has, with each of the Cores whose channel
 * at that path is not among the channels.
 */
export const useAbsent = (keys: channel.Key[], cores: string[]): Absent[] => {
  const origins = [...useOfChannels(keys).values()];
  const paths = unique.unique(origins.map(({ path }) => path));
  const absent = paths.flatMap((path) =>
    cores
      .filter((core) => !origins.some((o) => o.core === core && o.path === path))
      .map((core) => ({ core, path })),
  );
  const { data } = useResultAtPaths(
    absent.length === 0 ? null : { paths: absent.map(join) },
  );
  if (data == null) return [];
  return absent.map((a) => ({
    ...a,
    key: data.find(({ path }) => path === join(a))?.key,
  }));
};

/**
 * @returns a function that finds the channel with the same path on each of the Cores,
 * for channels that came from another Core.
 */
export const useFindSame = (
  cores: string[],
): ((keys: channel.Key[]) => Promise<channel.Key[]>) => {
  const client = Synnax.use();
  const names = useNames();
  return async (keys) => {
    if (client == null || keys.length === 0 || cores.length === 0) return [];
    const picked = await client.channels.retrieve({
      where: { key: { in: keys } },
      includePath: true,
    });
    const paths = picked.flatMap(({ path }) =>
      path != null && names.includes(topOf(path))
        ? cores
            .filter((core) => core !== topOf(path))
            .map((core) => join({ core, path: restOf(path) }))
        : [],
    );
    if (paths.length === 0) return [];
    const same = await client.channels.retrieve({ where: { path: { in: paths } } });
    return same.map(({ key }) => key);
  };
};
