// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link, Synnax } from "@synnaxlabs/client";
import type { TimeStamp } from "@synnaxlabs/x";

import type { Policy } from "@/feature/replication/store";
import { Core } from "@/platform/core";

export interface Item {
  path: string;
  kind: "project" | "folder" | "channel";
}

interface Channel {
  /** The paths of what holds the channel, from itself up. */
  chain: string[];
  size: number;
  start?: TimeStamp;
}

/** The channels of a Core that can go, and what holds them. */
export interface Content {
  items: Item[];
  channels: Channel[];
}

export interface CoreState {
  name: string;
  isHere: boolean;
  /** Absent while the Core cannot be read. */
  content?: Content;
  /** Why it cannot be read. */
  away?: { message: string; since?: TimeStamp };
  /** How its copies are late, when they are. */
  late?: string;
  lateSince?: TimeStamp;
}

// The Core's own measures of its memory, processor, and disk. No policy copies them.
const METRIC = /^sy_node_\d+_metrics_/;

const readContent = async (client: Synnax): Promise<Content> => {
  const [stored, allFolders, projects] = await Promise.all([
    client.channels.retrieve({ where: { virtual: false, builtin: { eq: false } } }),
    client.groups.retrieve({ where: { scope: { eq: "channel" } } }),
    client.projects.retrieve({}),
  ]);
  const channels = stored.filter(({ name }) => !METRIC.test(name));
  const own = new Set(
    stored.filter(({ name }) => METRIC.test(name)).map(({ group }) => group),
  );
  const folders = allFolders.filter(({ key }) => !own.has(key));
  const paths = new Map<string, string[]>();
  projects.forEach((p) => paths.set(p.key, [p.name]));
  const byKey = new Map(folders.map((f) => [f.key, f]));
  const chainOf = (key?: string | null): string[] => {
    if (key == null) return [];
    const known = paths.get(key);
    if (known != null) return known;
    const folder = byKey.get(key);
    if (folder == null) return [];
    const above = chainOf(folder.parent?.key);
    const chain = [
      above.length === 0 ? folder.name : `${above[0]}/${folder.name}`,
      ...above,
    ];
    paths.set(key, chain);
    return chain;
  };
  folders.forEach(({ key }) => chainOf(key));
  const items: Item[] = [
    ...projects.map((p): Item => ({ path: p.name, kind: "project" })),
    ...folders.map((f): Item => ({ path: chainOf(f.key)[0], kind: "folder" })),
  ];
  const usage =
    channels.length === 0
      ? null
      : await client.diskUsage(channels.map(({ key }) => key));
  const sizes = new Map(usage?.channels.map((c) => [c.key, c]) ?? []);
  const found = channels.map((c): Channel => {
    const above = chainOf(c.group ?? c.project);
    const path = above.length === 0 ? c.name : `${above[0]}/${c.name}`;
    items.push({ path, kind: "channel" });
    const used = sizes.get(c.key);
    return {
      chain: [path, ...above],
      size: used?.size.valueOf() ?? 0,
      start: used?.stored?.start,
    };
  });
  return {
    items: items.toSorted((a, b) => a.path.localeCompare(b.path)),
    channels: found,
  };
};

interface Held {
  client: Synnax;
  content?: Content;
  at: number;
}

const held = new WeakMap<Synnax, Map<string, Held>>();
const AGAIN = 30_000;

const readCore = async (entry: Held): Promise<Content> => {
  if (entry.content == null || Date.now() - entry.at > AGAIN) {
    entry.content = await readContent(entry.client);
    entry.at = Date.now();
  }
  return entry.content;
};

const readLinked = async (
  here: Synnax,
  { key, name, status }: link.Link,
  clients: Map<string, Held>,
): Promise<CoreState> => {
  const { state } = status?.details ?? {};
  if (state !== "connected") {
    clients.delete(key);
    const other = status?.description?.includes("this Core runs") === true;
    return {
      name,
      isHere: false,
      away: {
        message: other ? "Needs an update" : (status?.message ?? "Unknown"),
        // The time of this status starts again at each connect.
        since: other ? undefined : status?.time,
      },
    };
  }
  let entry = clients.get(key);
  if (entry == null) {
    entry = { client: await here.links.open(key), at: 0 };
    clients.set(key, entry);
  }
  const [content, statuses] = await Promise.all([
    readCore(entry),
    entry.client.statuses.retrieve({ key: ["copies/central"] }),
  ]);
  return {
    name,
    isHere: false,
    content,
    late: statuses[0]?.message,
    lateSince: statuses[0]?.time,
  };
};

const readCores = async (client: Synnax): Promise<CoreState[]> => {
  let clients = held.get(client);
  if (clients == null) {
    clients = new Map([["here", { client, at: 0 }]]);
    held.set(client, clients);
  }
  const mine = clients;
  const { details } = await client.connect();
  const links = await client.links.retrieve({ includeStatus: true });
  const others = await Promise.all(
    links.map(async (l) => {
      try {
        return await readLinked(client, l, mine);
      } catch (e) {
        console.error("failed to read a linked Core", e);
        return { name: l.name, isHere: false, away: { message: "No answer" } };
      }
    }),
  );
  const content = await readCore(mine.get("here")!);
  return [{ name: details.coreName ?? "This Core", isHere: true, content }, ...others];
};

/** This Core and those that it has a link to, read again and again. */
export const useCores = () => Core.usePoll(readCores);

const holds = (target: string | null, chain: string[]): boolean =>
  target == null || chain.includes(target);

/** The policy that answers for a channel: the nearest, unless it leaves it out. */
const answerOf = (policies: Policy[], chain: string[]): Policy | undefined => {
  const depth = ({ target }: Policy) =>
    target == null ? chain.length : chain.indexOf(target);
  const [nearest] = policies
    .filter(({ target }) => holds(target, chain))
    .toSorted((a, b) => depth(a) - depth(b));
  if (nearest == null) return undefined;
  const at = depth(nearest);
  return nearest.except.some((e) => chain.slice(0, at).includes(e))
    ? undefined
    : nearest;
};

export interface Preview {
  channels: number;
  /** How many of them did not go before. */
  added: number;
  /** About how many bytes of saved data the new ones have. */
  size: number;
  oldest?: TimeStamp;
  /** The policies of items inside the target, which keep their own answer. */
  nearer: Policy[];
}

/** What a policy sends, beside the others of its Core. */
export const preview = (
  { channels }: Content,
  policies: Policy[],
  draft: Policy,
): Preview => {
  const others = policies.filter((p) => p.id !== draft.id && p.target !== draft.target);
  const result: Preview = { channels: 0, added: 0, size: 0, nearer: [] };
  const inside = new Set<Policy>();
  channels.forEach(({ chain, size, start }) => {
    if (!holds(draft.target, chain)) return;
    const depth = draft.target == null ? chain.length : chain.indexOf(draft.target);
    others
      .filter(({ target }) => target != null && chain.slice(0, depth).includes(target))
      .forEach((p) => inside.add(p));
    if (answerOf([...others, draft], chain) !== draft) return;
    result.channels++;
    const before = answerOf(policies, chain);
    if (before != null) return;
    result.added++;
    result.size += size / draft.detail.every;
    if (start != null && (result.oldest == null || start.before(result.oldest)))
      result.oldest = start;
  });
  result.nearer = [...inside];
  return result;
};
