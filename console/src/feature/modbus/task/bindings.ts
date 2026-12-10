// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, modbus, NotFoundError, type Synnax } from "@synnaxlabs/client";
import { DataType, errors } from "@synnaxlabs/x";

import type { Channel, ReadChannel, WriteChannel } from "@/feature/modbus/task/types";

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
 * @returns the channel that the server binds to the value a read task channel reads,
 * with the index if one is given, or zero for none.
 */
export const readChannel = (
  { reads }: modbus.server.Server,
  ch: ReadChannel,
  index?: channel.Key,
): channel.Key => {
  const key = locationKey(readLocation(ch));
  return (
    reads.find(
      (b) => locationKey(b.location) === key && (index == null || b.index === index),
    )?.channel ?? 0
  );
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
    if (c.channel !== 0) held.set(c.channel, [...(held.get(c.channel) ?? []), c.key]);
  return (entry, key) => held.get(key)?.some((k) => k !== entry.key) ?? false;
};

/**
 * @returns each name, or the name with the first number from 2 up that makes it free.
 * A name is free when no channel holds it with any of the suffixes.
 */
export const freeNames = async (
  client: Synnax,
  names: string[],
  suffixes: string[] = [""],
): Promise<string[]> => {
  const out = [...names];
  const counts = names.map(() => 1);
  let pending = names.map((_, i) => i);
  while (pending.length > 0) {
    const candidates = pending.flatMap((i) => suffixes.map((s) => `${out[i]}${s}`));
    const found = await client.channels.retrieve(candidates);
    const taken = new Set(found.map(({ name }) => name));
    pending = pending.filter((i) => suffixes.some((s) => taken.has(`${out[i]}${s}`)));
    for (const i of pending) {
      counts[i] += 1;
      out[i] = `${names[i]}_${counts[i]}`;
    }
  }
  return out;
};

/** @returns whether the channel exists on the Core. */
export const channelExists = async (
  client: Synnax,
  key: channel.Key,
): Promise<boolean> => {
  if (key === 0) return false;
  try {
    await client.channels.retrieve(key);
    return true;
  } catch (e) {
    if (NotFoundError.matches(e)) return false;
    throw errors.fromUnknown(e);
  }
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
  reads?: modbus.server.Read[];
  writes?: modbus.server.Write[];
}

/**
 * Binds channels to their values on the server. A binding replaces the binding of the
 * same channel, a read binding of the same value and index, and a write binding that
 * sets one of its addresses. Sends nothing when the server already holds each binding.
 */
export const bind = async (
  client: Synnax,
  server: modbus.server.Server,
  { reads = [], writes = [] }: Bindings,
): Promise<void> => {
  let nextReads = server.reads;
  let readsChanged = false;
  for (const r of reads) {
    const key = locationKey(r.location);
    const same = (b: modbus.server.Read) =>
      locationKey(b.location) === key && b.index === r.index;
    if (nextReads.some((b) => same(b) && b.channel === r.channel)) continue;
    readsChanged = true;
    nextReads = [...nextReads.filter((b) => b.channel !== r.channel && !same(b)), r];
  }
  let nextWrites = server.writes;
  let writesChanged = false;
  for (const w of writes) {
    const key = locationKey(w.location);
    if (
      nextWrites.some((b) => locationKey(b.location) === key && b.channel === w.channel)
    )
      continue;
    writesChanged = true;
    nextWrites = [
      ...nextWrites.filter(
        (b) => b.channel !== w.channel && !writesOverlap(b.location, w.location),
      ),
      w,
    ];
  }
  const actions: modbus.server.Action[] = [];
  if (readsChanged)
    actions.push(modbus.server.set({ path: ["reads"], value: nextReads }));
  if (writesChanged)
    actions.push(modbus.server.set({ path: ["writes"], value: nextWrites }));
  if (actions.length > 0) await client.modbus.servers.dispatch(server.key, actions);
};
