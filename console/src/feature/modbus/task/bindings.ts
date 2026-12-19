// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, modbus, type Synnax } from "@synnaxlabs/client";
import { caseconv, DataType, id, map } from "@synnaxlabs/x";

import type { Channel, ReadChannel, WriteChannel } from "@/feature/modbus/task/types";
import { Task } from "@/platform/task";

const TABLES: Record<ReadChannel["type"], modbus.server.LocationType> = {
  coil: "coil",
  discrete_input: "discrete_input",
  holding_register: "holding_register",
  input_register: "input_register",
  holding_register_string: "holding_register",
  input_register_string: "input_register",
  holding_register_bit: "holding_register",
  input_register_bit: "input_register",
};

const readValue = (ch: ReadChannel): object | undefined => {
  if ("bit" in ch) return { type: "bit", bit: ch.bit };
  if ("length" in ch) return { type: "string", length: ch.length };
  if ("dataType" in ch) return { type: "whole", dataType: ch.dataType };
  return undefined;
};

/** @returns the value on the server that a read task channel reads. */
export const readLocation = (ch: ReadChannel): modbus.server.Location =>
  modbus.server.locationZ.parse({
    table: TABLES[ch.type],
    address: ch.address,
    value: readValue(ch),
  });

/** @returns the value on the server that a write task channel writes. */
export const writeLocation = (ch: WriteChannel): modbus.server.WriteLocation =>
  modbus.server.writeLocationZ.parse(
    ch.type === "coil"
      ? { table: "coil", address: ch.address }
      : {
          table: "holding_register",
          address: ch.address,
          value:
            ch.type === "holding_register_bit"
              ? { type: "bit", bit: ch.bit }
              : { type: "whole", dataType: ch.dataType },
        },
  );

type AnyLocation = modbus.server.Location | modbus.server.WriteLocation;

// Two locations hold the same value when their keys are equal.
const locationKey = (loc: AnyLocation): string => {
  if (!("value" in loc)) return `${loc.table}:${loc.address}`;
  const { value } = loc;
  const detail =
    value.type === "whole"
      ? value.dataType
      : value.type === "bit"
        ? value.bit
        : value.length;
  return `${loc.table}:${loc.address}:${value.type}:${detail}`;
};

/**
 * @returns the channels that the server binds to the value a read task channel reads,
 * in the order of the reads. Each index has its own read of a value.
 */
export const readChannels = (
  { reads }: modbus.server.Server,
  ch: ReadChannel,
): channel.Key[] => {
  const key = locationKey(readLocation(ch));
  return reads.filter((b) => locationKey(b.location) === key).map((b) => b.channel);
};

/**
 * @returns the command channel that the server binds to the value a write task channel
 * writes, or zero for none.
 */
export const commandChannel = (
  { writes }: modbus.server.Server,
  ch: WriteChannel,
): channel.Key => {
  const key = locationKey(writeLocation(ch));
  return writes.find((b) => locationKey(b.location) === key)?.channel ?? 0;
};

/**
 * @returns whether a channel of holders other than the entry holds a channel key. Such
 * a key belongs to that channel, not to the entry.
 */
export const heldBy = (
  holders: Channel[],
): ((entry: Channel, key: channel.Key) => boolean) => {
  const held = new Map<channel.Key, string[]>();
  for (const c of holders)
    if (c.channel !== 0) map.getOrInsert(held, c.channel, () => []).push(c.key);
  return (entry, key) => held.get(key)?.some((k) => k !== entry.key) ?? false;
};

// The addresses that a write sets, each with the bit it sets, or null for the whole
// address.
const writeCells = (loc: modbus.server.WriteLocation): Map<string, number | null> => {
  if (loc.table === "coil") return new Map([[`coil:${loc.address}`, null]]);
  const { value } = loc;
  if (value.type === "bit")
    return new Map([[`holding_register:${loc.address}`, value.bit]]);
  const count = Math.max(1, new DataType(value.dataType).density.valueOf() / 2);
  return new Map(
    Array.from({ length: count }, (_, i) => [
      `holding_register:${loc.address + i}`,
      null,
    ]),
  );
};

// Mirrors the Core, which refuses two writes that set the same address, unless each
// sets a different bit of it.
const writesOverlap = (
  a: modbus.server.WriteLocation,
  b: modbus.server.WriteLocation,
): boolean => {
  const cells = writeCells(b);
  for (const [cell, bit] of writeCells(a)) {
    if (!cells.has(cell)) continue;
    const other = cells.get(cell);
    if (bit == null || other == null || bit === other) return true;
  }
  return false;
};

export interface Bindings {
  reads?: Omit<modbus.server.Read, "key">[];
  writes?: Omit<modbus.server.Write, "key">[];
}

interface Binding {
  key: string;
  channel: channel.Key;
}

// Returns the actions that bind each wanted binding in the list at path, in order. A
// binding that the list already holds gives no action. Each wanted binding needs a key
// that no other binding ever had. With a reused key, the Core would skip the insert, or
// a remove from a stale copy would delete a newer binding.
const stage = <B extends Binding>(
  path: "reads" | "writes",
  stored: B[],
  wanted: B[],
  sameValue: (a: B, b: B) => boolean,
  conflicts: (a: B, b: B) => boolean,
): modbus.server.Action[] => {
  const actions: modbus.server.Action[] = [];
  let next = stored;
  for (const w of wanted) {
    if (next.some((b) => b.channel === w.channel && sameValue(b, w))) continue;
    const replaced = next.filter((b) => b.channel === w.channel || conflicts(b, w));
    actions.push(
      ...replaced.map(({ key }) => modbus.server.remove({ path: [path], key })),
      // The value takes the snake_case form that the Core stores. No entry has an empty
      // key, so the binding goes last.
      modbus.server.insert({
        path: [path],
        value: caseconv.camelToSnake(w),
        after: "",
      }),
    );
    next = [...next.filter((b) => !replaced.includes(b)), w];
  }
  return actions;
};

const sameLocation = <B extends { location: AnyLocation }>(a: B, b: B): boolean =>
  locationKey(a.location) === locationKey(b.location);

// Returns the index of each channel of a wanted read, and of each stored read at the
// value of a wanted read. A channel that is gone, or that the caller cannot retrieve,
// has no entry.
const readIndexes = async (
  client: Synnax,
  stored: modbus.server.Read[],
  wanted: Omit<modbus.server.Read, "key">[],
): Promise<Map<channel.Key, channel.Key>> => {
  if (wanted.length === 0) return new Map();
  const values = new Set(wanted.map((r) => locationKey(r.location)));
  const keys = [
    ...wanted.map((r) => r.channel),
    ...stored.filter((b) => values.has(locationKey(b.location))).map((b) => b.channel),
  ];
  const channels = await Task.retrieveVisible(client, [...new Set(keys)]);
  return new Map(channels.map((ch) => [ch.key, ch.isIndex ? ch.key : ch.index]));
};

/**
 * Binds channels to their values on the server. A binding replaces the binding of the
 * same channel, a read binding of the same value whose channel has the same index, and
 * a write binding that sets one of its addresses. A virtual channel has no index, so
 * its read replaces no read of another channel. A read binding whose channel the caller
 * cannot retrieve stays. Sends nothing when the server already holds each
 * binding.
 * @throws {ValidationError} if another deploy bound the channel of a binding, or an
 * address of a write binding, since the server was read.
 */
export const bind = async (
  client: Synnax,
  server: modbus.server.Server,
  { reads = [], writes = [] }: Bindings,
): Promise<void> => {
  const indexes = await readIndexes(client, server.reads, reads);
  const actions = [
    ...stage(
      "reads",
      server.reads,
      reads.map((r) => ({ ...r, key: id.create() })),
      sameLocation,
      (b, w) =>
        sameLocation(b, w) &&
        (indexes.get(w.channel) ?? 0) !== 0 &&
        indexes.get(b.channel) === indexes.get(w.channel),
    ),
    ...stage(
      "writes",
      server.writes,
      writes.map((w) => ({ ...w, key: id.create() })),
      sameLocation,
      (a, b) => writesOverlap(a.location, b.location),
    ),
  ];
  if (actions.length > 0) await client.modbus.servers.dispatch(server.key, actions);
};
