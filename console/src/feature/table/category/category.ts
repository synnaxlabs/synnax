// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, table } from "@synnaxlabs/client";
import { type Table, Unit } from "@synnaxlabs/pluto";
import { record } from "@synnaxlabs/x";

import { MultiEdit } from "@/platform/multiedit";

/**
 * A group of properties that a person edits in one Properties tab and pastes on its
 * own.
 */
export type Key = "style" | "telemetry" | "redline" | "control";

/** The categories, in the order of the Properties tabs. */
export const KEYS: Key[] = ["style", "telemetry", "redline", "control"];

/** The name of each category, as its Properties tab shows it. */
export const NAMES: Record<Key, string> = {
  style: "Style",
  telemetry: "Telemetry",
  redline: "Redline",
  control: "Control",
};

/** The fields that each type of cell declares. */
export const FIELDS = MultiEdit.fieldsByVariant(table.CELL_CONFIG_SCHEMAS);

type Config = Table.Cell.Config;

type Field = MultiEdit.Field<Config>;

// These fields tell what a cell shows, not how it looks, so no paste sets them.
type Content =
  | "variant"
  | "value"
  | "label"
  | "channel"
  | "stateChannel"
  | "commandChannel"
  | "units"
  | "enumeration";

// The type makes a new field of a cell choose a category or join the content.
const CATEGORIES: Record<Exclude<Field, Content>, Key> = {
  textColor: "style",
  fillColor: "style",
  textStyle: "style",
  level: "style",
  sparkline: "style",
  precision: "telemetry",
  notation: "telemetry",
  rollingAverage: "telemetry",
  stalenessTimeout: "telemetry",
  redline: "redline",
  mode: "control",
  onClickDelay: "control",
  step: "control",
};

const sharedFields = (source: Config, target: Config, category: Key): Field[] =>
  record
    .keys(CATEGORIES)
    .filter(
      (field) =>
        CATEGORIES[field] === category &&
        FIELDS.get(source.variant)?.has(field) &&
        FIELDS.get(target.variant)?.has(field),
    );

/**
 * @returns whether a paste of the category from the source can change the target. Every
 * cell has a fill and borders, so a style always can.
 */
export const applies = (source: Config, target: Config, category: Key): boolean =>
  category === "style" || sharedFields(source, target, category).length > 0;

/** Reads the unit of a channel. Returns empty text when it has none. */
export type UnitOf = (key: channel.Key) => string;

/**
 * @returns the target with the properties of the source in the given categories. A
 * paste never sets a channel, text, units, an enumeration, or a field that the target
 * does not have. A redline and a step convert to the unit of the target.
 */
export const paste = (
  source: Config,
  target: Config,
  categories: Key[],
  unitOf: UnitOf,
): Config => {
  const from: record.Unknown = { ...source };
  if (source.variant === "readout" && target.variant === "readout") {
    from.sparkline = {
      ...source.sparkline,
      channels: target.sparkline.channels,
    };
    if (categories.includes("redline") && source.redline.bands.length > 0)
      from.redline = Unit.carry(source, unitOf(source.channel), {
        recorded: unitOf(target.channel),
        units: target.units,
      }).redline;
  }
  if (
    source.variant === "setpoint" &&
    target.variant === "setpoint" &&
    categories.includes("control") &&
    source.step != null
  )
    from.step = Unit.carry(source, unitOf(source.commandChannel), {
      recorded: unitOf(target.commandChannel),
      units: target.units,
    }).step;
  const next: record.Unknown = { ...target };
  for (const category of categories)
    for (const field of sharedFields(source, target, category))
      if (from[field] === undefined) delete next[field];
      else next[field] = from[field];
  return table.cellConfigZ.parse(next);
};
