// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Schematic } from "@synnaxlabs/pluto";

import { MultiEdit } from "@/platform/multiedit";

/**
 * A group of properties that a person edits in one Properties tab and pastes on its
 * own.
 */
export type Key = "style" | "label" | "telemetry" | "control";

/** The categories, in the order of the Properties tabs. */
export const KEYS: Key[] = ["style", "label", "telemetry", "control"];

/** The name of each category, as its Properties tab shows it. */
export const NAMES: Record<Key, string> = {
  style: "Style",
  label: "Label",
  telemetry: "Telemetry",
  control: "Control",
};

type Config = Schematic.ElementConfig;

const FIELDS = MultiEdit.fieldsByVariant(schematic.ELEMENT_CONFIG_SCHEMAS);

// Fields that mean the same thing in every kind of element, so they paste across kinds.
const SHARED: Record<Key, string[]> = {
  style: [
    "color",
    "strokeColor",
    "fillColor",
    "textColor",
    "levelColor",
    "axisColor",
    "strokeWidth",
  ],
  label: [],
  telemetry: ["stalenessTimeout", "precision", "notation", "rollingAverage"],
  control: ["control"],
};

// Fields whose meaning depends on the kind, so they paste only within one kind.
const OWN: Record<Key, string[]> = {
  style: [
    "scale",
    "borderRadius",
    "level",
    "size",
    "barWidth",
    "caretHidden",
    "caretSide",
    "caretVisible",
    "levelHidden",
    "scaleHidden",
    "scaleVisible",
  ],
  label: [],
  telemetry: [],
  control: [],
};

/**
 * The fields that hold the color that tells what an element is, in order of
 * preference: a symbol's color, then a stroke, then a fill, then a text color.
 */
export const MAIN_COLORS = ["color", "strokeColor", "fillColor", "textColor"] as const;

/** A field that can hold the main color of an element. */
export type MainColor = (typeof MAIN_COLORS)[number];

// A symbol label pastes all but its text onto another symbol. A line label holds only
// its text, its size, and where its copies are, so only the size pastes to or from one.
const SYMBOL_LABEL = ["level", "orientation", "direction", "maxInlineSize", "align"];
const LINE_LABEL = ["level"];

const has = (config: Config, field: string): boolean =>
  FIELDS.get(config.variant)?.has(field) === true;

const fieldOf = (config: Config, field: string): unknown =>
  (config as Record<string, unknown>)[field];

/** @returns the field that holds the main color of the element, if it has one. */
export const mainColorOf = (config: Config): MainColor | undefined =>
  MAIN_COLORS.find((f) => has(config, f));

const labelOf = (config: Config): Record<string, unknown> | undefined => {
  const label = fieldOf(config, "label");
  return typeof label === "object" && label != null
    ? (label as Record<string, unknown>)
    : undefined;
};

// The fields that a paste of the category from the source sets on the target.
const writes = (
  source: Config,
  target: Config,
  category: Key,
): Array<[string, unknown]> => {
  const out: Array<[string, unknown]> = [];
  // The main colors pair up, so neither pastes by name onto a second color.
  const main = category === "style" ? mainColorOf(target) : undefined;
  const from = category === "style" ? mainColorOf(source) : undefined;
  for (const f of SHARED[category])
    if (has(source, f) && has(target, f) && f !== main && f !== from)
      out.push([f, fieldOf(source, f)]);
  if (source.variant === target.variant)
    for (const f of OWN[category])
      if (has(target, f)) out.push([f, fieldOf(source, f)]);
  if (category === "style") {
    if (main != null && from != null) out.push([main, fieldOf(source, from)]);
    if (Schematic.Edge.isConfig(source) && Schematic.Edge.isConfig(target))
      out.push(["variant", source.variant]);
  }
  if (category === "label") {
    const from = labelOf(source);
    const to = labelOf(target);
    if (from != null && to != null) {
      const lines = Schematic.Edge.isConfig(source) || Schematic.Edge.isConfig(target);
      const keys = lines ? LINE_LABEL : SYMBOL_LABEL;
      out.push([
        "label",
        { ...to, ...Object.fromEntries(keys.map((k) => [k, from[k]])) },
      ]);
    }
  }
  return out;
};

/** @returns whether a paste of the category from the source changes the target. */
export const applies = (source: Config, target: Config, category: Key): boolean =>
  writes(source, target, category).length > 0;

/**
 * @returns the target with the properties of the source in the given categories. A
 * paste never sets channels, label text, a position, or a field that the target does
 * not have. A color pastes onto the main color of the target.
 */
export const paste = (source: Config, target: Config, categories: Key[]): Config => {
  const next: Record<string, unknown> = { ...target };
  for (const c of categories)
    for (const [field, value] of writes(source, target, c))
      if (value === undefined) delete next[field];
      else next[field] = value;
  return schematic.elementConfigZ.parse(next);
};
