// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type link, type replication, resource, type status } from "@synnaxlabs/client";
import { compare, strings } from "@synnaxlabs/x";
import type { z } from "zod";

/** A status with its details as the Core sent them. */
export type Status = status.Status<z.ZodUnknown>;

/** What a Core says of the policies that it keeps and of the copies that it sends. */
export interface Reading {
  /** What it keeps a copy of. */
  policies: readonly replication.policy.Policy[];
  /** Its own links, each with its status. */
  links: readonly link.Link[];
  /** The statuses of the policies and the copies on its links, by key. */
  statuses: ReadonlyMap<status.Key, Status>;
  /** The names of what the policies copy from it, by the text of the ID. */
  names: ReadonlyMap<string, string>;
}

/** A Core that the Console reads. */
export interface Core {
  /** The key of its cluster, or null until this Core has reached it once. */
  cluster: string | null;
  name: string;
  /** What it says, or null while it does not answer. */
  reading: Reading | null;
  /** Why it does not answer. Absent while nobody knows yet. */
  reason?: string;
}

/** How a policy goes on one Core that sends. */
export interface Sender {
  cluster: string;
  name: string;
  /** Absent when all is well, or when nobody can tell. */
  level?: "warning" | "error";
  /** What a person sees, in a few words. */
  message: string;
  /** Why, and what to do. */
  description?: string;
}

/** A policy on the Core that keeps it. */
export interface Line {
  /** Unique in the cluster, as two Cores can have a policy with one key. */
  key: string;
  policy: replication.policy.Policy;
  /** The Core that gets the copies. */
  to: { cluster: string; name: string };
  /** What it copies. */
  title: string;
  /** Each name in it, for the search. The title holds only the first of many. */
  names: string[];
  /** What it leaves out, or why it copies nothing. */
  beside: string;
  from: string;
  /** Whether it names only single channels. */
  isOfChannels: boolean;
  senders: Sender[];
}

const EVERYTHING = "Everything";
export const EVERY_CORE = "Every Core";
const UP_TO_DATE = "Up to date";

/** @returns the key of the status of the policies that go over a link. */
export const policiesStatusKey = (key: link.Key): status.Key =>
  `replication_policies:${key}`;

/** @returns the key of the status of the copies that a Core sends over a link. */
export const copiesStatusKey = (key: link.Key): status.Key => `replication:${key}`;

const clusterOf = ({ status }: link.Link): string | undefined =>
  status?.details.cluster;

export interface Named {
  type: resource.ID["type"];
  /** Absent for what its Core does not name now. */
  name?: string;
}

const KINDS = [
  { type: "project", noun: "project" },
  { type: "group", noun: "folder" },
  { type: "channel", noun: "channel" },
] as const;

/** @returns how many there are of each kind, such as "1 folder and 2 channels". */
export const countText = (items: readonly Named[]): string =>
  strings.naturalLanguageJoin(
    KINDS.flatMap(({ type, noun }) => {
      const same = items.filter((item) => item.type === type);
      // Two Cores can have a folder with one name, and a person chose it once.
      const known = new Set(same.map(({ name }, i) => name ?? i));
      return known.size === 0 ? [] : strings.count(known.size, noun);
    }),
  );

const namesOf = (items: readonly Named[]): string[] =>
  [...new Set(items.flatMap(({ name }) => name ?? []))].sort(compare.natural);

/** Names one or two things, or the first of many. Counts ones that nobody can read. */
export const describe = (items: readonly Named[]): string => {
  if (items.some(({ name }) => name == null)) return countText(items);
  const names = namesOf(items);
  return names.length < 3
    ? strings.naturalLanguageJoin(names)
    : `${names[0]} and ${names.length - 1} others`;
};

const LEVELS: Partial<Record<status.Variant, Sender["level"]>> = {
  warning: "warning",
  error: "error",
};

/** Whether the status of the policies over a link is about this policy. */
const concerns = (
  { variant, details }: Status,
  key: replication.policy.Key,
  parse: (details: unknown) => replication.policy.Details | undefined,
): boolean => {
  if (variant === "success") return false;
  const parsed = parse(details);
  // A delivery that failed is for every policy, and has no answers yet.
  return (
    parsed == null ||
    parsed.answers.length === 0 ||
    parsed.answers.some(({ policy }) => policy === key)
  );
};

/** What to look up while the lines are made. */
interface Cluster {
  byKey: ReadonlyMap<string, Core>;
  parse: (details: unknown) => replication.policy.Details | undefined;
}

const senderOf = (
  { byKey, parse }: Cluster,
  cluster: string,
  to: Core,
  policy: replication.policy.Policy,
): Sender => {
  const sender = byKey.get(cluster);
  const found = to.reading?.links.find((l) => clusterOf(l) === cluster);
  const named = {
    cluster,
    name: sender?.name ?? found?.name ?? "Unknown Core",
  };
  if (found == null)
    return { ...named, level: "error", message: `Not linked to ${to.name}` };
  const { status: connection } = found;
  if (connection != null && connection.details.state !== "connected")
    return {
      ...named,
      level: LEVELS[connection.variant],
      message: connection.message,
      description: connection.description,
    };
  const delivery = to.reading?.statuses.get(policiesStatusKey(found.key));
  if (delivery != null && concerns(delivery, policy.key, parse))
    return {
      ...named,
      level: LEVELS[delivery.variant],
      message: delivery.message,
      description: delivery.description,
    };
  if (sender?.reading == null) return { ...named, message: "No status" };
  const back = sender.reading.links.find((l) => clusterOf(l) === to.cluster);
  const copies = back && sender.reading.statuses.get(copiesStatusKey(back.key));
  if (copies == null) return { ...named, message: "Starting" };
  const level = LEVELS[copies.variant];
  return {
    ...named,
    level,
    message: level == null ? UP_TO_DATE : copies.message,
    description: level == null ? undefined : copies.description,
  };
};

const byName = compare.by<{ name: string }, string>(
  ({ name }) => name,
  compare.natural,
);

const lineOf = (
  cluster: Cluster,
  to: Core & { cluster: string; reading: Reading },
  policy: replication.policy.Policy,
): Line => {
  const { key, every, cores } = policy;
  const senders = new Set(cores.map(({ core }) => core));
  if (every)
    to.reading.links.forEach((l) => {
      const key = clusterOf(l);
      if (key != null && key !== to.cluster) senders.add(key);
    });
  const named = (core: string, ids: readonly resource.ID[]): Named[] => {
    const names = cluster.byKey.get(core)?.reading?.names;
    return ids.map((id) => ({
      type: id.type,
      name: names?.get(resource.idToString(id)),
    }));
  };
  const isWhole = every || cores.some(({ everything }) => everything);
  const targets = cores.flatMap(({ core, targets }) => named(core, targets));
  // Beside a Core that sends everything, one that sends a part must not look the same.
  const parts = cores.filter(({ everything }) => isWhole && !everything);
  const except = cores.flatMap(({ core, except }) => named(core, except));
  const isEmpty = !isWhole && targets.length === 0;
  const all = [...senders]
    .map((core) => senderOf(cluster, core, to, policy))
    .sort(byName);
  const nameOf = (core: string): string | undefined =>
    all.find(({ cluster }) => cluster === core)?.name;
  let title = isWhole ? EVERYTHING : describe(targets);
  if (isEmpty) title = "Nothing";
  const limits = parts.map(
    ({ core, targets }) => `only ${describe(named(core, targets))} of ${nameOf(core)}`,
  );
  if (except.length > 0) limits.unshift(`except ${describe(except)}`);
  return {
    key: `${to.cluster}/${key}`,
    policy,
    to: { cluster: to.cluster, name: to.name },
    title,
    names: namesOf([...targets, ...except]),
    beside: isEmpty ? "What it named is deleted" : limits.join(", "),
    from: every
      ? EVERY_CORE
      : all.length > 2
        ? strings.count(all.length, "Core")
        : all.map(({ name }) => name).join(", "),
    isOfChannels: !isWhole && !isEmpty && targets.every((t) => t.type === "channel"),
    senders: all,
  };
};

/** @returns each Core once, as two links can lead to one Core. */
const distinct = (cores: readonly Core[]): (Core & { cluster: string })[] => {
  const byKey = new Map<string, Core & { cluster: string }>();
  cores.forEach((core) => {
    const { cluster } = core;
    if (cluster == null || byKey.get(cluster)?.reading != null) return;
    byKey.set(cluster, { ...core, cluster });
  });
  return [...byKey.values()];
};

const isReadable = <C extends Core>(core: C): core is C & { reading: Reading } =>
  core.reading != null;

export interface CreateLinesParams {
  cores: readonly Core[];
  /** Reads the details of a status, or returns undefined for other details. */
  parse: (details: unknown) => replication.policy.Details | undefined;
}

/** @returns the policies of every Core that answers, by the Core that keeps them. */
export const createLines = ({ cores, parse }: CreateLinesParams): Line[] => {
  const known = distinct(cores);
  const byKey = new Map(known.map((core) => [core.cluster, core]));
  const cluster = { byKey, parse };
  return known
    .filter(isReadable)
    .flatMap((to) => to.reading.policies.map((p) => lineOf(cluster, to, p)))
    .sort((a, b) => byName(a.to, b.to) || compare.natural(a.title, b.title));
};

/** @returns the state of a policy in a few words. */
export const stateText = ({ senders }: Line): string => {
  if (senders.length === 0) return "No linked Cores";
  if (senders.length === 1) return senders[0].message;
  const fine = senders.filter(({ message }) => message === UP_TO_DATE).length;
  return fine === senders.length
    ? UP_TO_DATE
    : `${fine} of ${senders.length} up to date`;
};

/** Whether it takes the color of an error. A warning does not, as most go by. */
export const isBroken = ({ level }: Pick<Sender, "level">): boolean =>
  level === "error";

/** @returns what each Core that does not answer keeps from the list. */
export const missingTexts = (cores: readonly Core[]): string[] =>
  cores.flatMap(({ name, reading, reason }) =>
    reading == null && reason != null
      ? [`Policies kept on ${name} are not shown. ${strings.completeSentence(reason)}`]
      : [],
  );

/** @returns what the policies copy from each Core, to read its name there. */
export const namedIn = (cores: readonly Core[]): Map<string, resource.ID[]> => {
  const all = new Map<string, Map<string, resource.ID>>();
  cores.forEach(({ reading }) =>
    reading?.policies.forEach(({ cores }) =>
      cores.forEach(({ core, targets, except }) => {
        const ids = all.get(core) ?? new Map<string, resource.ID>();
        all.set(core, ids);
        [...targets, ...except].forEach((id) => ids.set(resource.idToString(id), id));
      }),
    ),
  );
  return new Map(
    [...all].map(([core, ids]) => [
      core,
      // In one order, so the same things are the same query.
      [...ids].sort(([a], [b]) => compare.codePoints(a, b)).map(([, id]) => id),
    ]),
  );
};
