// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { errors, unit as xUnit } from "@synnaxlabs/x";
import * as z from "zod";

import { channel } from "@/channel";
import { NotFoundError, ValidationError } from "@/errors";
import type { ChannelRetriever } from "@/framer/adapter/adapter";
import type { Frame } from "@/framer/frame";
import type { UnitSelection } from "@/framer/types.gen";

// The unit of a read that gives each sample in the unit that it was recorded in.
const STORED = "stored";
// The key of samples in a unit that the reader named, and that the channel never had.
const NAMED = 65_534;
// The key of samples whose unit was lost.
const UNKNOWN = 65_535;

export const unitParamsZ = z.union([
  z.string(),
  z.map(channel.lookupZ, z.string()),
  z.record(z.string(), z.string()),
]);

/**
 * One unit for every channel of a call, such as "psi", or a map or a record of channel
 * to unit. A record makes each key a string, so a key that is also the name of another
 * channel of the call needs a map.
 */
export type UnitParams = z.input<typeof unitParamsZ>;

/** Options for a call that reads samples. */
export interface ReadUnitOptions {
  /**
   * The unit to get the samples in, such as "psi": see {@link UnitParams}. A channel
   * that it does not name comes in its own unit. Samples that do not convert come as
   * they were recorded, and their series says which unit they are in. "stored" gives
   * the samples of every channel as they were recorded.
   */
  unit?: UnitParams;
}

/** The unit of every channel of a call, or of each key. */
type KeyedUnits = string | Map<channel.Key, string>;

const textOf = (crude: string): string => {
  const text = xUnit.normalize(crude);
  if (text === "") throw new ValidationError("a unit cannot be empty");
  return text;
};

const keyUnits = async (
  params: UnitParams,
  lookups: channel.Lookup[],
  payloads: channel.Payload[],
  retrieveChannels: ChannelRetriever,
): Promise<KeyedUnits> => {
  if (typeof params === "string") return textOf(params);
  const entries: [channel.Lookup, string][] =
    params instanceof Map
      ? [...params]
      : Object.entries(params).map(([property, unit]) => [
          lookups.includes(property) ? property : channel.recordLookup(property),
          unit,
        ]);
  const found = await retrieveChannels(entries.map(([lookup]) => lookup));
  return new Map(
    found.map(({ key }, i) => {
      const [lookup, unit] = entries[i];
      if (!payloads.some((p) => p.key === key))
        throw new ValidationError(
          `cannot use a unit for channel ${lookup}, which is not in the list of channels`,
        );
      const text = textOf(unit);
      if (text === STORED)
        throw new ValidationError(
          `cannot use the unit "${STORED}" for channel ${lookup} alone: use it for all channels`,
        );
      return [key, text];
    }),
  );
};

/**
 * @param lookups - The channels of the write. A property of a record that holds only
 * digits names one of them by its name first, and is a key otherwise.
 * @param payloads - The channel of each lookup.
 * @returns the unit of each key that params names. One unit for every channel leaves
 * out the channels that hold no numbers.
 * @throws {NotFoundError} if params names a channel that does not exist.
 * @throws {ValidationError} if params names a channel that is not in lookups, or if a
 * unit is empty.
 */
export const unitsOfWrite = async (
  params: UnitParams,
  lookups: channel.Lookup[],
  payloads: channel.Payload[],
  retrieveChannels: ChannelRetriever,
): Promise<Record<channel.Key, string>> => {
  const units = await keyUnits(params, lookups, payloads, retrieveChannels);
  if (units instanceof Map) return Object.fromEntries(units);
  if (units === STORED)
    throw new ValidationError(`cannot write samples in the unit "${STORED}"`);
  return Object.fromEntries(
    payloads
      .filter(({ dataType }) => xUnit.measures(dataType))
      .map(({ key }) => [key, units]),
  );
};

interface ChannelUnit {
  // The units that the channel has had, as text.
  texts: Record<channel.UnitKey, string>;
  // The unit that the reader gets the samples in, or empty text for none.
  text: string;
}

/**
 * The unit that a reader gets each of its channels in. It stays the same for as long as
 * it reads the channel.
 */
export class ReadUnits {
  private readonly retrieveChannels: ChannelRetriever;
  private readonly chosen?: KeyedUnits;
  private readonly channels = new Map<channel.Key, ChannelUnit>();
  // The unit of each channel that no request named yet: its text, or the key of a unit
  // that has none.
  private readonly unsent = new Map<channel.Key, string | channel.UnitKey>();

  private constructor(retrieveChannels: ChannelRetriever, chosen?: KeyedUnits) {
    this.retrieveChannels = retrieveChannels;
    this.chosen = chosen;
  }

  /**
   * @param lookups - The channels of the reader. A property of a record that holds only
   * digits names one of them by its name first, and is a key otherwise.
   * @param payloads - The channel of each lookup.
   * @throws {NotFoundError} if params names a channel that does not exist.
   * @throws {ValidationError} if params names a channel that is not in lookups, if it
   * names "stored" for one channel, or if a unit is empty.
   */
  static async open(
    params: UnitParams | undefined,
    lookups: channel.Lookup[],
    payloads: channel.Payload[],
    retrieveChannels: ChannelRetriever,
  ): Promise<ReadUnits> {
    return new ReadUnits(
      retrieveChannels,
      params == null
        ? undefined
        : await keyUnits(params, lookups, payloads, retrieveChannels),
    );
  }

  /**
   * Replaces the channels of the reader. A channel that it had keeps its unit.
   * @param renewed - The channels that take the unit that they have now.
   */
  update(payloads: channel.Payload[], renewed: channel.Key[]): void {
    const keys = new Set(payloads.map(({ key }) => key));
    renewed.forEach((key) => keys.delete(key));
    for (const key of this.channels.keys())
      if (!keys.has(key)) this.channels.delete(key);
    for (const { key, units, unitKey, unit } of payloads) {
      if (this.channels.has(key)) continue;
      const chosen = this.chosen instanceof Map ? this.chosen.get(key) : this.chosen;
      const text = chosen == null || chosen === STORED ? unit : chosen;
      this.channels.set(key, { texts: units ?? {}, text });
      if (text !== "") this.unsent.set(key, text);
      else if (Object.keys(units ?? {}).length > 0) this.unsent.set(key, unitKey);
    }
  }

  /**
   * @returns the units for the next request: those of the channels that no request
   * named yet, or undefined for none. The Core keeps the unit of any other channel,
   * also when its label changes.
   */
  take(): UnitSelection | undefined {
    if (this.chosen === STORED) return { stored: true, texts: {}, keys: {} };
    if (this.unsent.size === 0) return undefined;
    const selection: UnitSelection = { stored: false, texts: {}, keys: {} };
    this.unsent.forEach((unit, key) => {
      if (typeof unit === "string") selection.texts[key] = unit;
      else selection.keys[key] = unit;
    });
    this.unsent.clear();
    return selection;
  }

  /**
   * Asks the Core for the unit of the samples in frame that are in one that the reader
   * does not know. A writer can add a unit to a channel at any time, and its samples
   * can arrive before the change of the channel.
   */
  async learn(frame: Frame): Promise<void> {
    let unknown: Map<channel.Key, Record<channel.UnitKey, string>> | undefined;
    frame.forEach((col, { unitKey }) => {
      if (unitKey === 0 || unitKey >= NAMED || typeof col !== "number") return;
      const ch = this.channels.get(col);
      if (ch == null || unitKey in ch.texts) return;
      unknown ??= new Map();
      unknown.set(col, { ...unknown.get(col), [unitKey]: "" });
    });
    if (unknown == null) return;
    await Promise.all(
      [...unknown].map(async ([key, missing]) => {
        const units = await this.retrieveUnits(key);
        const ch = this.channels.get(key);
        // A label that changed since the open does not change the unit of the reader.
        if (ch != null) ch.texts = { ...missing, ...units, ...ch.texts };
      }),
    );
  }

  private async retrieveUnits(key: channel.Key): Promise<channel.Payload["units"]> {
    try {
      const [{ units }] = await this.retrieveChannels([key], { refresh: true });
      return units;
    } catch (err) {
      // The samples of a channel that was deleted since can still arrive.
      if (NotFoundError.matches(err)) return undefined;
      throw errors.fromUnknown(err);
    }
  }

  /**
   * Gives each series of a frame with keys its unit, and marks each one that did not
   * convert to the unit of the reader.
   */
  label(frame: Frame): void {
    frame.forEach((col, series) => {
      if (typeof col !== "number") return;
      const ch = this.channels.get(col);
      if (ch == null || series.unitKey === UNKNOWN) return;
      const text = series.unitKey === NAMED ? ch.text : ch.texts[series.unitKey];
      if (text == null || text === "" || !xUnit.measures(series.dataType)) return;
      series.unit = text;
      if (this.chosen === STORED || ch.text === "" || ch.text === text) return;
      series.targetUnit = ch.text;
    });
  }
}
