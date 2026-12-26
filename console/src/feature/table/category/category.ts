// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import type { Table } from "@synnaxlabs/pluto";
import type { record } from "@synnaxlabs/x";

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

// Text, channels, units, and enumerations tell what a cell shows, not how it looks, so
// they are in no category.
const CATEGORY_FIELDS: Record<Key, readonly string[]> = {
  style: [
    "textColor",
    "fillColor",
    "stalenessColor",
    "level",
    "weight",
    "align",
    "location",
    "sparkline",
  ],
  telemetry: ["precision", "notation", "rollingAverage", "stalenessTimeout"],
  redline: ["redline"],
  control: ["mode", "onClickDelay"],
};

const sharedFields = (source: Config, target: Config, category: Key): string[] =>
  CATEGORY_FIELDS[category].filter(
    (field) =>
      FIELDS.get(source.variant)?.has(field) && FIELDS.get(target.variant)?.has(field),
  );

/**
 * @returns whether a paste of the category from the source can change the target. Every
 * cell has a fill and borders, so a style always can.
 */
export const applies = (source: Config, target: Config, category: Key): boolean =>
  category === "style" || sharedFields(source, target, category).length > 0;

/**
 * @returns the target with the properties of the source in the given categories. A
 * paste never sets a channel, text, units, an enumeration, or a field that the target
 * does not have.
 */
export const paste = (source: Config, target: Config, categories: Key[]): Config => {
  const from: record.Unknown = { ...source };
  if (source.variant === "readout" && target.variant === "readout")
    from.sparkline = {
      ...source.sparkline,
      channels: target.sparkline.channels,
    };
  const next: record.Unknown = { ...target };
  for (const category of categories)
    for (const field of sharedFields(source, target, category))
      if (from[field] === undefined) delete next[field];
      else next[field] = from[field];
  return table.cellConfigZ.parse(next);
};
