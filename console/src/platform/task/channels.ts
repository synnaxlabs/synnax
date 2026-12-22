// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  AccessDeniedError,
  channel,
  NotFoundError,
  PathError,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { DataType, deep, errors, primitive } from "@synnaxlabs/x";

/** @returns the channel with the given key, or null when it does not exist or is 0. */
const retrieveChannel = async (
  client: Client,
  key: channel.Key,
): Promise<channel.Channel | null> => {
  if (!primitive.isNonZero(key)) return null;
  try {
    return await client.channels.retrieve(key);
  } catch (e) {
    if (NotFoundError.matches(e)) return null;
    throw errors.fromUnknown(e);
  }
};

/** @returns the keys of the channels at keys that hold no samples. */
const retrieveEmpty = async (
  client: Client,
  keys: channel.Key[],
): Promise<Set<channel.Key>> => {
  if (keys.length === 0) return new Set();
  try {
    const latest = await client.readLatest(keys, 1);
    return new Set(keys.filter((key) => latest.get(key).length === 0));
  } catch (e) {
    // A caller who cannot read a channel cannot know that it is empty.
    if (AccessDeniedError.matches(e)) return new Set();
    throw errors.fromUnknown(e);
  }
};

/**
 * @returns the channels at names or keys that a failed deploy can have left. A deploy
 * that lost its connection leaves channels, as its cleanup fails too. Such a channel is
 * in no folder and holds no samples, and no record uses it. No other channel is on it,
 * except that a left index can hold channels that no record uses. A virtual channel
 * stores no samples, so nothing tells a left one from a live one, and none returns.
 */
const retrieveLeft = async (
  client: Client,
  at: { names: string[] } | { keys: channel.Key[] },
): Promise<channel.Channel[]> => {
  const values = "names" in at ? at.names : at.keys;
  if (values.length === 0) return [];
  // A name or key under "and" filters, so the Core leaves out a channel that the caller
  // cannot retrieve instead of denying the request.
  const found = await client.channels.retrieve({
    where: {
      and: ["names" in at ? { name: { in: at.names } } : { key: { in: at.keys } }],
    },
    includeUses: true,
  });
  const checks = found
    .filter((ch) => ch.group == null && !ch.virtual)
    .flatMap((ch) => {
      const { uses = [] } = ch;
      if (uses.length === 0) return [{ ch, keys: [ch.key] }];
      if (!ch.isIndex || uses.some(({ id }) => id.type !== "channel")) return [];
      return [{ ch, keys: uses.map(({ id }) => Number(id.key)) }];
    });
  if (checks.length === 0) return [];
  // This also counts the records that the caller cannot retrieve.
  const unused = new Set(
    (
      await client.channels.retrieve({
        where: {
          and: [{ key: { in: checks.flatMap(({ keys }) => keys) } }],
          used: { eq: false },
        },
      })
    ).map(({ key }) => key),
  );
  const free = checks.filter(({ keys }) => keys.every((key) => unused.has(key)));
  const empty = await retrieveEmpty(
    client,
    free.map(({ ch }) => ch.key),
  );
  return free.flatMap(({ ch }) => (empty.has(ch.key) ? [ch] : []));
};

/** @returns the data channels at names that a failed deploy can have left, by name. */
export const retrieveLeftChannels = async (
  client: Client,
  names: string[],
): Promise<Map<string, channel.Channel>> =>
  new Map(
    (await retrieveLeft(client, { names }))
      .filter(({ isIndex }) => !isIndex)
      .map((ch) => [ch.name, ch]),
  );

/** @returns the key of each index at names that a failed deploy can have left. */
export const retrieveLeftIndexes = async (
  client: Client,
  names: string[],
): Promise<Map<string, channel.Key>> =>
  new Map(
    (await retrieveLeft(client, { names }))
      .filter(({ isIndex }) => isIndex)
      .map(({ name, key }) => [name, key]),
  );

/**
 * Creates an index for each of names. An index that a failed deploy left under the name
 * takes the place of a new one.
 *
 * @param created - Gets the key of each new index, so that the caller can delete it
 * when the deploy fails.
 * @param held - The channels that this deploy already uses, which it cannot take. No
 * record can use them yet, so they look left.
 * @returns the key of each index, in the order of names.
 */
export const createIndexes = async (
  client: Client,
  names: string[],
  created: channel.Key[],
  held: channel.Key[] = [],
): Promise<channel.Key[]> => {
  const keys = await retrieveLeftIndexes(client, names);
  for (const [name, key] of keys) if (held.includes(key)) keys.delete(name);
  const missing = names.filter((name) => !keys.has(name));
  if (missing.length > 0) {
    const indexes = await client.channels.create(
      missing.map((name) => ({ name, dataType: "timestamp", isIndex: true })),
    );
    created.push(...indexes.map(({ key }) => key));
    indexes.forEach(({ key }, i) => keys.set(missing[i], key));
  }
  return names.map((name) => keys.get(name) ?? 0);
};

/** A channel that a deploy creates on an index. */
export interface IndexedChannel {
  name: string;
  dataType: channel.New["dataType"];
  index: channel.Key;
}

/**
 * Creates channels on their indexes. A channel that a failed deploy left with the same
 * name, data type, and index takes the place of a new one.
 *
 * @param created - Gets the key of each new channel, so that the caller can delete it
 * when the deploy fails.
 * @returns the key of each channel, in the order of channels.
 */
export const createChannels = async (
  client: Client,
  channels: IndexedChannel[],
  created: channel.Key[] = [],
): Promise<channel.Key[]> => {
  const lefts = await retrieveLeftChannels(
    client,
    channels.map(({ name }) => name),
  );
  const keys = channels.map(({ name, dataType, index }) => {
    const left = lefts.get(name);
    if (left == null || left.index !== index) return 0;
    if (!left.dataType.equals(dataType)) return 0;
    // Each channel takes another one, so a repeated name fails in the Core.
    lefts.delete(name);
    return left.key;
  });
  const missing = channels.filter((_, i) => keys[i] === 0);
  if (missing.length === 0) return keys;
  const made = (await client.channels.create(missing)).map(({ key }) => key);
  created.push(...made);
  let next = 0;
  return keys.map((key) => (key === 0 ? made[next++] : key));
};

/**
 * Creates a Core channel for values of dataType. A fixed-density channel gets its own
 * index named `${name}_time`; a variable-density one is virtual. A fixed-density
 * channel and an index that a failed deploy left take the place of new ones.
 */
const createChannelWithIndex = async (
  client: Client,
  name: string,
  dataType: string,
): Promise<channel.Channel> => {
  if (new DataType(dataType).isVariable)
    return await client.channels.create({ name, dataType, virtual: true });
  const [index] = await createIndexes(client, [`${name}_time`], []);
  const [key] = await createChannels(client, [{ name, dataType, index }]);
  return await client.channels.retrieve(key);
};

/** The channels of one read source, as the properties of a device store them. */
export interface ReadChannelProps {
  channels: Record<string, channel.Key>;
}

/** A field of a read source that gets a channel. */
export interface ReadChannelField {
  key: string;
  pointer: string;
  channel: channel.Key;
  name: string;
  dataType: string;
  /** A disabled field gets no channel. */
  disabled?: boolean;
  /** The channel that a new channel of the field replaces, as it no longer suits it. */
  replaces?: channel.Key;
}

/** Where a device stores the channels of one read source. */
export interface StoredChannels {
  /** The read properties of the device. Updated in place. */
  read: Record<string, ReadChannelProps>;
  /** The key of the source in read. */
  key: string;
}

export interface PlanReadChannelsArgs<F extends ReadChannelField> {
  /** Reads for every source that the task plans, and names their new channels. */
  planner: Planner;
  /** What the device stores for the source. Absent when it stores nothing. */
  props?: ReadChannelProps;
  /**
   * The index that the source keeps, when the caller found it from channels that the
   * source no longer binds. With none, planning finds the index from the channels.
   */
  index?: channel.Key;
  /** The fields of the source. */
  fields: F[];
  /**
   * Prefix of a generated channel name. A new index takes the name of the index field,
   * or `${namePrefix}_time` when the source has none.
   */
  namePrefix: string;
  /** Key of the field whose channel is the index. */
  indexKey: string;
  /**
   * Whether a field stores its samples on the index of the source. Defaults to every
   * fixed-density field.
   */
  indexed?: (field: F) => boolean;
}

/** The channels that deploying gives a read source, found with reads alone. */
export interface ReadChannelPlan {
  /**
   * What the device stores for the source before deploying creates a channel. Null
   * when the device stores nothing for it until then.
   */
  props: ReadChannelProps | null;
  /**
   * The existing index that the indexed channels of the source go on. 0 when deploying
   * creates the index, or when the source needs none.
   */
  index: channel.Key;
  /** The name of the index that deploying creates, if it creates one. */
  newIndex?: string;
  /** The index named newIndex that a failed deploy left, which deploying takes. */
  leftIndex?: channel.Key;
  /** The key of the field whose channel is the index of the source. */
  indexField?: string;
  /** The existing channel of each other enabled field, by key. */
  channels: Record<string, channel.Key>;
  /**
   * The channels that deploying creates for fields, in order. An indexed one stores its
   * samples on the index of the source. One with left takes that channel, which a
   * failed deploy left, instead.
   */
  creates: { key: string; name: string; indexed: boolean; left?: channel.Key }[];
  /** Replaced channels that deploying moves to a numbered name before it creates. */
  renames: { key: channel.Key; name: string }[];
}

const isFixed = (field: ReadChannelField): boolean =>
  !new DataType(field.dataType).isVariable;

/** The name of a new index of arrival times, after the prefix of its source. */
export const ARRIVAL_NAME = "time";

/** Holds a name for a channel that deploying creates, which has no key yet. */
const NEW_HOLDER = 0;

/** What a channel that a failed deploy left must be to take the place of a new one. */
export type Takes =
  | { variant: "index" }
  /** A data channel on index. 0 suits no channel, as the index does not exist yet. */
  | { variant: "data"; dataType: string; index: channel.Key }
  /** A command channel on a left index of its own, other than the channels of held. */
  | { variant: "command"; dataType: string; held: ReadonlySet<channel.Key> };

/**
 * Reads what the Core holds for a plan of channels, from what planChannels loads, and
 * names new channels as the Core will hold them after deploying. Plan every source of a
 * task with one planner, in deploy order, so that a source sees the names that earlier
 * sources claim.
 */
export interface Planner {
  /**
   * @returns the channel with key, or null when it does not exist or is 0. Loading it
   * fails when the caller cannot retrieve it.
   */
  retrieve: (key: channel.Key) => channel.Channel | null;
  /**
   * @returns the channel with key, or null when it does not exist, the caller cannot
   * retrieve it, or key is 0. Use it for channels that other tasks own.
   */
  retrieveVisible: (key: channel.Key) => channel.Channel | null;
  /** Reads the channels that hold each name, or a numbered form of it. */
  readNames: (names: string[]) => void;
  /**
   * @returns the name that a new channel takes for name. A taken name gets the first
   * free number, such as `_2`. With takes, a name is also free when a failed deploy
   * left a channel under it that suits takes, unless the plan reads that channel by
   * key.
   */
  claim: (name: string, takes?: Takes) => string;
  /**
   * @returns the index that claim gives the name of for an index named name, when a
   * failed deploy left it. Else null.
   */
  leftIndex: (name: string) => channel.Channel | null;
  /**
   * @returns the data channel that a failed deploy left under name, or null. Use it for
   * a name that claim returned.
   */
  left: (name: string) => channel.Channel | null;
  /** @returns the numbered name that ch moves to, which frees its own. */
  move: (ch: channel.Channel) => string;
}

/** What planChannels loaded from the Core. */
interface Loaded {
  /** Each loaded key, with null for a key that has no channel. */
  channels: Map<channel.Key, channel.Channel | null>;
  /** The keys that loaded only through retrieveVisible. */
  visibleOnly: Set<channel.Key>;
  /** The names whose channels are loaded, with those of their numbered forms. */
  names: Set<string>;
  /** The channels that hold each name. Names need not be unique. */
  holders: Map<string, channel.Key[]>;
  /** The channels that a failed deploy left under names, and their left indexes. */
  lefts: Map<channel.Key, channel.Channel>;
}

/** What a run of a plan read that was not loaded. */
interface Misses {
  keys: Set<channel.Key>;
  visible: Set<channel.Key>;
  names: Set<string>;
}

const createMisses = (): Misses => ({
  keys: new Set(),
  visible: new Set(),
  names: new Set(),
});

const hasMisses = ({ keys, visible, names }: Misses): boolean =>
  keys.size > 0 || visible.size > 0 || names.size > 0;

/**
 * @returns a planner with no claims that reads from loaded and adds each read that
 * loaded lacks to misses. A missed read answers as if no channel holds it.
 */
const createPlanner = (loaded: Loaded, misses: Misses): Planner => {
  const holders = new Map<string, Set<channel.Key>>();
  const holdersOf = (name: string): Set<channel.Key> => {
    let keys = holders.get(name);
    if (keys == null) {
      keys = new Set(loaded.holders.get(name));
      holders.set(name, keys);
    }
    return keys;
  };
  const read = (name: string): void => {
    if (!loaded.names.has(name)) misses.names.add(name);
  };
  const suits = (ch: channel.Channel, takes: Takes): boolean => {
    if (takes.variant === "index") return ch.isIndex;
    if (ch.isIndex || !ch.dataType.equals(takes.dataType)) return false;
    if (takes.variant === "data") return ch.index === takes.index;
    const index = loaded.lefts.get(ch.index);
    return index?.name === `${ch.name}_time` && !takes.held.has(ch.key);
  };
  const leftAt = (name: string): channel.Channel | null => {
    const [key, ...others] = holdersOf(name);
    return others.length > 0 ? null : (loaded.lefts.get(key) ?? null);
  };
  const free = (name: string, takes?: Takes): string => {
    read(name);
    const isFree = (candidate: string): boolean => {
      if (holdersOf(candidate).size === 0) return true;
      const left = leftAt(candidate);
      return takes != null && left != null && suits(left, takes);
    };
    let candidate = name;
    for (let n = 2; !isFree(candidate); n++) candidate = `${name}_${n}`;
    return candidate;
  };
  return {
    retrieve: (key) => {
      if (!primitive.isNonZero(key)) return null;
      const ch = loaded.channels.get(key);
      if (ch === undefined || loaded.visibleOnly.has(key)) misses.keys.add(key);
      return ch ?? null;
    },
    retrieveVisible: (key) => {
      if (!primitive.isNonZero(key)) return null;
      const ch = loaded.channels.get(key);
      if (ch === undefined) misses.visible.add(key);
      return ch ?? null;
    },
    readNames: (names) => names.forEach(read),
    claim: (name, takes) => {
      const claimed = free(name, takes);
      holdersOf(claimed).add(NEW_HOLDER);
      return claimed;
    },
    leftIndex: (name) => leftAt(free(name, { variant: "index" })),
    left: (name) =>
      [...holdersOf(name)]
        .map((key) => loaded.lefts.get(key))
        .find((ch) => ch?.isIndex === false) ?? null,
    move: (ch) => {
      const moved = free(ch.name);
      holdersOf(ch.name).delete(ch.key);
      holdersOf(moved).add(ch.key);
      return moved;
    },
  };
};

const escapeRegex = (text: string): string =>
  text.replace(/[\\^$.|?*+()[\]{}]/g, "\\$&");

/**
 * @returns the channels at keys that the caller can retrieve. A key that no channel
 * holds, or whose channel the caller cannot retrieve, returns no channel.
 */
export const retrieveVisible = async (
  client: Client,
  keys: channel.Key[],
): Promise<channel.Channel[]> =>
  keys.length === 0
    ? []
    : // The Core denies a request that names a key the caller cannot retrieve, but
      // keys under "and" filter, so it leaves those channels out instead.
      await client.channels.retrieve({ where: { and: [{ key: { in: keys } }] } });

/**
 * Loads what misses holds into loaded, with one read of keys, one of visible keys, and
 * one of names, and then one read of each kind for the indexes of the channels that it
 * loads. When a channel that the plan does not read by key holds a name, more reads
 * find if a failed deploy left it.
 */
const load = async (client: Client, loaded: Loaded, misses: Misses): Promise<void> => {
  const keys = [...misses.keys];
  const visible = [...misses.visible].filter((key) => !misses.keys.has(key));
  const names = [...misses.names];
  // Also matches each numbered form, such as `_2`, that claim and move can give.
  const regex = `^(?:${names.map(escapeRegex).join("|")})(?:_[0-9]+)?$`;
  const [channels, visibleChannels, holders] = await Promise.all([
    keys.length === 0 ? [] : client.channels.retrieve(keys),
    retrieveVisible(client, visible),
    names.length === 0 ? [] : client.channels.retrieve({ where: { name: { regex } } }),
  ]);
  // A strict read loads again an index that loaded only through retrieveVisible.
  const unloaded = (chs: channel.Channel[], strict: boolean): channel.Key[] => [
    ...new Set(
      chs
        .map(({ index }) => index)
        .filter(
          (key) =>
            primitive.isNonZero(key) &&
            (!loaded.channels.has(key) || (strict && loaded.visibleOnly.has(key))),
        ),
    ),
  ];
  const set = (keys: channel.Key[], chs: channel.Channel[], strict: boolean) => {
    for (const key of keys) {
      loaded.channels.set(key, null);
      if (strict) loaded.visibleOnly.delete(key);
      else loaded.visibleOnly.add(key);
    }
    for (const ch of chs) loaded.channels.set(ch.key, ch);
  };
  set(keys, channels, true);
  set(visible, visibleChannels, false);
  const indexes = unloaded(channels, true);
  const visibleIndexes = unloaded(visibleChannels, false).filter(
    (key) => !indexes.includes(key),
  );
  const [indexChannels, visibleIndexChannels] = await Promise.all([
    indexes.length === 0 ? [] : client.channels.retrieve(indexes),
    retrieveVisible(client, visibleIndexes),
  ]);
  set(indexes, indexChannels, true);
  set(visibleIndexes, visibleIndexChannels, false);
  for (const name of names) loaded.names.add(name);
  for (const { name, key } of holders)
    loaded.holders.set(name, [...(loaded.holders.get(name) ?? []), key]);
  // A plan reads the channels of its own task and device by key, so none of them is one
  // that a failed deploy left.
  const lefts = await retrieveLeft(client, {
    keys: holders.map(({ key }) => key).filter((key) => !loaded.channels.has(key)),
  });
  for (const ch of lefts) loaded.lefts.set(ch.key, ch);
  const leftIndexes = await retrieveLeft(client, {
    keys: lefts
      .filter((ch) => !ch.isIndex && !loaded.lefts.has(ch.index))
      .map(({ index }) => index),
  });
  for (const ch of leftIndexes) loaded.lefts.set(ch.key, ch);
};

/**
 * Plans with what the Core holds, in two runs of plan. The first run finds what plan
 * reads, one batch loads it with the index of each channel, and the second run gives
 * the result. It retrieves channels at most 3 times, unless a channel that plan does
 * not read by key holds one of its names. plan must have no side effects, and must read
 * each key and name that it can need before it branches on what it reads.
 * It can also read the index of a channel that it read.
 *
 * @throws an error when the second run reads something that the first did not, which is
 * a defect of plan.
 */
export const planChannels = async <P>(
  client: Client,
  plan: (planner: Planner) => P,
  signal?: AbortSignal,
): Promise<P> => {
  const loaded: Loaded = {
    channels: new Map(),
    visibleOnly: new Set(),
    names: new Set(),
    holders: new Map(),
    lefts: new Map(),
  };
  const first = createMisses();
  const planned = plan(createPlanner(loaded, first));
  if (!hasMisses(first)) return planned;
  await load(client, loaded, first);
  signal?.throwIfAborted();
  const second = createMisses();
  const replanned = plan(createPlanner(loaded, second));
  if (hasMisses(second))
    throw new Error(
      `a channel plan read keys [${[...second.keys, ...second.visible].join(", ")}] ` +
        `and names ` +
        `[${[...second.names].join(", ")}] only after its load`,
    );
  return replanned;
};

/**
 * Plans the channel of every enabled field of a read source: the one it has, if it
 * exists, the one the device stores for its pointer, or a new one. A stored channel on
 * another index than the source's is not reused. The index of the source is index, if
 * it exists. Else it is the channel of the index field when that is an index, the index
 * of a live channel of the source, or the index of a stored channel. The index field
 * and each new indexed channel get it, or a new index when none exists. A new channel
 * whose name is taken gets a number, such as `_2`, and fields claim their names before
 * a new index. A replaced channel that holds the name of its replacement moves to a
 * numbered name first, so the replacement keeps the plain one. A channel or index that
 * a failed deploy left under a new name takes the place of a new one. The device stores
 * the channel of the index field under its pointer. Changes neither the fields nor
 * props.
 */
export const planReadChannels = <F extends ReadChannelField>({
  planner,
  props: stored,
  index: keptKey = 0,
  fields,
  namePrefix,
  indexKey,
  indexed = isFixed,
}: PlanReadChannelsArgs<F>): ReadChannelPlan => {
  const props: ReadChannelProps = stored == null ? { channels: {} } : deep.copy(stored);
  let saves = stored != null;
  const enabled = fields.filter(({ disabled }) => !disabled);
  const indexField = enabled.find(({ key }) => key === indexKey);
  const nameOf = (field: F): string =>
    primitive.isNonZero(field.name)
      ? field.name
      : `${namePrefix}${channel.escapeInvalidName(field.pointer)}`;
  const indexName =
    indexField == null ? `${namePrefix}_${ARRIVAL_NAME}` : nameOf(indexField);
  const keptIndex = planner.retrieve(keptKey);
  const current = new Map(enabled.map((f) => [f.key, planner.retrieve(f.channel)]));
  const held = new Map(
    enabled.map((f) => [f.key, planner.retrieve(props.channels[f.pointer])]),
  );
  const everyStored = Object.values(props.channels).map((key) => planner.retrieve(key));
  const replaced = new Map(
    enabled.map((f) => [f.key, planner.retrieve(f.replaces ?? 0)]),
  );
  planner.readNames([...enabled.map(nameOf), indexName]);
  const own =
    indexField == null
      ? null
      : (current.get(indexField.key) ?? held.get(indexField.key) ?? null);
  const live = enabled.filter(indexed).map((f) => current.get(f.key) ?? null);
  const index = keptIndex?.key ?? recoverIndex(own, [...live, ...everyStored]);
  const channels: Record<string, channel.Key> = {};
  const bind = (field: F): boolean => {
    const kept = held.get(field.key);
    const ch =
      current.get(field.key) ??
      (kept == null || onOtherIndex(kept, index) ? null : kept);
    if (ch == null) return false;
    channels[field.key] = ch.key;
    return true;
  };
  const unbound: F[] = [];
  for (const field of enabled)
    if (field !== indexField && !bind(field)) unbound.push(field);
  const needsIndex =
    enabled.some(indexed) && (indexField != null || unbound.some(indexed));
  const takesIndex = needsIndex || keptIndex != null;
  const createsIndex = takesIndex && !primitive.isNonZero(index);
  if (indexField != null && !takesIndex && !bind(indexField)) unbound.push(indexField);
  const at = indexField?.pointer;
  if (takesIndex && !createsIndex && at != null && props.channels[at] !== index) {
    props.channels[at] = index;
    saves = true;
  }
  const planned = unbound.map(nameOf);
  const named = unbound.map((field, i): [F, string] => [field, planned[i]]);
  if (createsIndex && indexField != null) named.push([indexField, indexName]);
  const renames: ReadChannelPlan["renames"] = [];
  for (const [field, name] of named) {
    const old = replaced.get(field.key);
    if (old == null || old.name !== name) continue;
    renames.push({ key: old.key, name: planner.move(old) });
  }
  const leftIndex = createsIndex ? planner.leftIndex(indexName) : null;
  const creates: ReadChannelPlan["creates"] = unbound.map((field, i) => {
    const on = createsIndex ? (leftIndex?.key ?? 0) : index;
    if (!indexed(field))
      return { key: field.key, name: planner.claim(planned[i]), indexed: false };
    const name = planner.claim(planned[i], {
      variant: "data",
      dataType: field.dataType,
      index: on,
    });
    return { key: field.key, name, indexed: true, left: planner.left(name)?.key };
  });
  const newIndex = createsIndex
    ? planner.claim(indexName, { variant: "index" })
    : undefined;
  return {
    props: saves ? props : null,
    index: takesIndex && !createsIndex ? index : 0,
    newIndex,
    leftIndex: leftIndex?.key,
    indexField: indexField != null && takesIndex ? indexField.key : undefined,
    channels,
    creates,
    renames,
  };
};

/**
 * Renames and creates the channels of plan, gives each enabled field its channel, and
 * stores the props of plan in stored. Gives and stores each new channel as it creates
 * it, so a failure keeps the channels created before it.
 *
 * @param fields - The fields that plan was made for. Each enabled one gets its channel
 * in place.
 */
export const applyReadChannels = async (
  client: Client,
  plan: ReadChannelPlan,
  fields: ReadChannelField[],
  stored?: StoredChannels,
): Promise<void> => {
  for (const { key, name } of plan.renames) await client.channels.rename(key, name);
  const props = deep.copy(plan.props ?? { channels: {} });
  const save = () => {
    if (stored != null) stored.read[stored.key] = props;
  };
  if (plan.props != null) save();
  let { index } = plan;
  if (plan.newIndex != null) {
    index =
      plan.leftIndex ??
      (
        await client.channels.create({
          name: plan.newIndex,
          dataType: "timestamp",
          isIndex: true,
        })
      ).key;
    const indexField = fields.find(({ key }) => key === plan.indexField);
    if (indexField != null) props.channels[indexField.pointer] = index;
    save();
  }
  for (const field of fields) {
    const ch = field.key === plan.indexField ? index : plan.channels[field.key];
    if (ch != null) field.channel = ch;
  }
  // With no index field, only a channel on it keeps a new index stored.
  let unheld =
    plan.newIndex != null && plan.leftIndex == null && plan.indexField == null
      ? index
      : 0;
  try {
    for (const { key, name, indexed, left } of plan.creates) {
      const field = fields.find((f) => f.key === key);
      if (field == null) throw new Error(`no field has the key ${key}`);
      const ch =
        left ??
        (
          await client.channels.create({
            name,
            dataType: field.dataType,
            ...(indexed ? { index } : { virtual: true }),
          })
        ).key;
      if (indexed) unheld = 0;
      field.channel = ch;
      props.channels[field.pointer] = ch;
      save();
    }
  } catch (err) {
    if (unheld !== 0) await client.channels.delete(unheld).catch(console.error);
    throw errors.fromUnknown(err);
  }
};

/**
 * @returns the name of the channel that deploying creates for the field with key, or
 * undefined when the field keeps a channel.
 */
export const newChannelName = (
  plan: ReadChannelPlan,
  key: string,
): string | undefined =>
  key === plan.indexField
    ? plan.newIndex
    : plan.creates.find((create) => create.key === key)?.name;

/** @returns the index of ch: its own key for an index, or 0 for a virtual channel. */
const indexOf = (ch: channel.Channel): channel.Key => (ch.isIndex ? ch.key : ch.index);

/**
 * @returns whether ch is on another index than index. A virtual channel is on none, so
 * it is on no other index.
 */
const onOtherIndex = (ch: channel.Channel, index: channel.Key): boolean => {
  const own = indexOf(ch);
  return primitive.isNonZero(own) && primitive.isNonZero(index) && own !== index;
};

/**
 * @returns own when it is an index. Else the first index among those of channels, or 0.
 */
const recoverIndex = (
  own: channel.Channel | null,
  channels: (channel.Channel | null)[],
): channel.Key => {
  if (own?.isIndex === true) return own.key;
  for (const ch of channels)
    if (ch != null && primitive.isNonZero(indexOf(ch))) return indexOf(ch);
  return 0;
};

/**
 * @returns the index that the new channels of a form join: the index of channels, the
 * existing channels that the form already maps for one kind of port, in port order. A
 * channel that is null or virtual has none. When they sit on several indexes, the one
 * named name wins, then the first that exists. 0 when none has an index. Read each
 * channel through planner first, so that its index loads with it.
 */
export const retrieveSharedIndex = (
  planner: Planner,
  channels: (channel.Channel | null)[],
  name: string,
): channel.Key => {
  const indexes = [
    ...new Set(
      channels
        .flatMap((ch) => (ch == null ? [] : [indexOf(ch)]))
        .filter(primitive.isNonZero),
    ),
  ]
    .map((key) => planner.retrieveVisible(key))
    .filter((ch) => ch != null);
  return (indexes.find((ch) => ch.name === name) ?? indexes.at(0))?.key ?? 0;
};

/**
 * Creates the shared index named name for a form whose mapped channels have no index,
 * or takes the one that a failed deploy left.
 *
 * @param held - The channels that this deploy already uses, as for createIndexes.
 * @throws an error that names the index when a channel that no failed deploy left holds
 * its name, since it could be the index of another device.
 */
export const createSharedIndex = async (
  client: Client,
  name: string,
  created: channel.Key[],
  held: channel.Key[] = [],
): Promise<channel.Key> => {
  try {
    return (await createIndexes(client, [name], created, held))[0];
  } catch (e) {
    if (!PathError.matches(e)) throw errors.fromUnknown(e);
    const taken = await client.channels.retrieve({ name: [name] });
    if (taken.length === 0) throw errors.fromUnknown(e);
    throw new Error(
      `A channel named ${name} already exists. Rename or delete it, or give the ` +
        "task a channel that it indexes, then deploy again.",
      { cause: e },
    );
  }
};

/**
 * Deletes the new index with each channel of names on it, in one delete: the Core
 * refuses to delete an index that a channel it keeps still uses.
 */
const deleteSharedIndex = async (
  client: Client,
  index: channel.Key,
  names: string[],
): Promise<void> => {
  const named =
    names.length === 0 ? [] : await client.channels.retrieve({ name: names });
  const on = named
    .filter((ch) => !ch.isIndex && ch.index === index)
    .map((ch) => ch.key);
  await client.channels.delete([...on, index]);
};

/** Where the new channels of a form find their index. */
export interface SharedIndexSpec {
  /** The index that retrieveSharedIndex found, or 0. */
  found: channel.Key;
  /** The name of the index to create when found is 0. */
  name: string;
  /** The names of the channels that the deploy can create on the index. */
  names: string[];
}

/**
 * Runs deploy, which creates the new channels of a form and binds them to the device.
 * deploy calls index for the key of the shared index. When found is 0, the first call
 * creates the index named name, or takes the one that a failed deploy left. If deploy
 * then fails, a new index is deleted with each channel of names that sits on it, so
 * that a retry can take the name again.
 *
 * @throws an error that names the index when a channel that no failed deploy left holds
 * its name, since it could be the index of another device.
 * @throws the error of deploy.
 */
export const withSharedIndex = async <T>(
  client: Client,
  { found, name, names }: SharedIndexSpec,
  deploy: (index: () => Promise<channel.Key>) => Promise<T>,
): Promise<T> => {
  const created: channel.Key[] = [];
  let shared = found;
  const index = async (): Promise<channel.Key> => {
    if (primitive.isZero(shared))
      shared = await createSharedIndex(client, name, created);
    return shared;
  };
  try {
    return await deploy(index);
  } catch (e) {
    if (created.length > 0)
      await deleteSharedIndex(client, created[0], names).catch((cleanup: unknown) =>
        console.error("failed to delete the new index", cleanup),
      );
    throw errors.fromUnknown(e);
  }
};

/** What a write target needs from its command channel. */
export interface CommandChannelSpec {
  /** The key of the target in the write properties of the device. */
  propertiesKey: string;
  /** The channel the target has now, or 0. */
  channel: channel.Key;
  /** The name of a channel to create. */
  name: string;
  dataType: string;
  /**
   * The data types of an existing channel that can carry the commands of the target. A
   * current or stored channel of another data type is replaced. When absent, every
   * channel can.
   */
  dataTypes?: string[];
  /**
   * The channels that the device stores for entries that no target has. With no channel
   * that suits, the target keeps the one that has name and suits, unless an earlier
   * target keeps it.
   */
  former?: channel.Key[];
}

/**
 * What deploying does for the command channel of a write target: keep a channel, or
 * create one by name after moving the replaced channel that holds it.
 */
export type CommandChannelPlan =
  | { keeps: channel.Key }
  | { creates: string; moves?: { channel: channel.Channel; name: string } };

const planCommandChannel = (
  planner: Planner,
  write: Record<string, channel.Key>,
  {
    propertiesKey,
    channel: current,
    name,
    dataType,
    dataTypes,
    former = [],
  }: CommandChannelSpec,
  kept: ReadonlySet<channel.Key>,
): CommandChannelPlan => {
  const suits = (ch: channel.Channel) =>
    dataTypes == null || dataTypes.includes(ch.dataType.toString());
  const ch = planner.retrieve(current);
  const stored = planner.retrieve(write[propertiesKey]);
  const formers = former
    .filter((key) => !kept.has(key))
    .map((key) => planner.retrieve(key));
  planner.readNames([name]);
  if (ch != null && suits(ch)) return { keeps: current };
  if (stored != null && suits(stored)) return { keeps: stored.key };
  const reused = formers.find((c) => c?.name === name && suits(c));
  if (reused != null) return { keeps: reused.key };
  const holder = [ch, stored].find((c) => c?.name === name);
  const moves =
    holder == null ? undefined : { channel: holder, name: planner.move(holder) };
  // An earlier target of this deploy can have a new channel that no record uses yet.
  const held = new Set([...Object.values(write), ...kept]);
  return {
    creates: planner.claim(name, { variant: "command", dataType, held }),
    moves,
  };
};

/** @returns the name of the channel that plan creates, or undefined if it keeps one. */
export const newCommandChannelName = (
  plan: CommandChannelPlan | undefined,
): string | undefined => (plan != null && "creates" in plan ? plan.creates : undefined);

/**
 * Plans the command channels of the write targets of a task, in deploy order, as
 * configureCommandChannels gives them. Changes nothing.
 *
 * @returns the plan of the first target of each properties key, by that key. A later
 * target of the key with no channel gets the same channel.
 */
export const planCommandChannels = (
  planner: Planner,
  write: Record<string, channel.Key>,
  specs: CommandChannelSpec[],
): Map<string, CommandChannelPlan> => {
  const plans = new Map<string, CommandChannelPlan>();
  const kept = new Set<channel.Key>();
  for (const spec of specs) {
    // Deploying stores the channel of the first target, so a later one adopts it.
    if (plans.has(spec.propertiesKey)) continue;
    const plan = planCommandChannel(planner, write, spec, kept);
    if ("keeps" in plan) kept.add(plan.keeps);
    plans.set(spec.propertiesKey, plan);
  }
  return plans;
};

const configure = async (
  client: Client,
  write: Record<string, channel.Key>,
  spec: CommandChannelSpec,
  kept: ReadonlySet<channel.Key>,
): Promise<channel.Key> => {
  const plan = await planChannels(client, (planner) =>
    planCommandChannel(planner, write, spec, kept),
  );
  if ("keeps" in plan) {
    write[spec.propertiesKey] = plan.keeps;
    return plan.keeps;
  }
  if (plan.moves != null) {
    const { channel: ch, name } = plan.moves;
    await client.channels.rename(ch.key, name);
    // The index created with the channel moves with it.
    const index = await retrieveChannel(client, ch.index);
    if (index?.name === `${ch.name}_time`)
      await client.channels.rename(index.key, `${name}_time`);
  }
  const cmdCh = await createChannelWithIndex(client, plan.creates, spec.dataType);
  write[spec.propertiesKey] = cmdCh.key;
  return cmdCh.key;
};

/**
 * Gives a write target a command channel: the one it has, the one the device stores for
 * its key, the former channel that has the name of a new one, the one that a failed
 * deploy left under that name, or a new one. A replaced
 * channel that holds the name of the new one moves to a numbered name first. Another
 * channel that holds it gives the new one the first free number, such as `_2`.
 *
 * @param write - The write properties of the device. Updated in place.
 * @returns the command channel.
 */
export const configureCommandChannel = async (
  client: Client,
  write: Record<string, channel.Key>,
  spec: CommandChannelSpec,
): Promise<channel.Key> => await configure(client, write, spec, new Set());

/**
 * Gives each write target a command channel, in order, as configureCommandChannel does.
 * A former channel that an earlier target keeps is not free for a later one.
 *
 * @param write - The write properties of the device. Updated in place.
 * @param onConfigured - Called with the index and channel of each target as it gets
 * the channel, so a failure keeps the channels of the targets before it.
 * @returns the command channel of each target.
 */
export const configureCommandChannels = async (
  client: Client,
  write: Record<string, channel.Key>,
  specs: CommandChannelSpec[],
  onConfigured?: (i: number, key: channel.Key) => void,
): Promise<channel.Key[]> => {
  const kept = new Set<channel.Key>();
  const keys: channel.Key[] = [];
  for (const [i, spec] of specs.entries()) {
    const key = await configure(client, write, spec, kept);
    kept.add(key);
    keys.push(key);
    onConfigured?.(i, key);
  }
  return keys;
};
