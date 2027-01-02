// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, schematic } from "@synnaxlabs/client";
import { Schematic, Unit } from "@synnaxlabs/pluto";
import { type closedBounds, type DataType, primitive } from "@synnaxlabs/x";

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

/** The fields that each kind of element declares. */
export const FIELDS = MultiEdit.fieldsByVariant(schematic.ELEMENT_CONFIG_SCHEMAS);

// A symbol label pastes all but its text onto another symbol. A line label and a symbol
// label share only their look and whether they show, so only those paste between them.
const LINE_LABEL = ["hidden", "textStyle", "textColor"];
const SYMBOL_LABEL = [...LINE_LABEL, "direction", "maxInlineSize", "align"];

const has = (config: Config, field: string): boolean =>
  !(config.variant === "vacuum" && field === "strokeColor") &&
  FIELDS.get(config.variant)?.has(field) === true;

const fieldOf = (config: Config, field: string): unknown =>
  (config as Record<string, unknown>)[field];

const takesEnds = (config: Config): boolean =>
  (config.variant === "tank" || config.variant === "symbol") &&
  Schematic.Node.takesEnds(config);

/** @returns whether the element can show a readout. */
export const takesReadout = (
  config: Config,
  specOf: Schematic.Node.SpecOf,
): config is schematic.SymbolNodeConfig =>
  !Schematic.Edge.isConfig(config) && Schematic.Node.takesReadout(config, specOf);

/** @returns the key of the custom symbol that the element draws, if it draws one. */
export const customSymbolOf = (config: Config): schematic.symbol.Key | undefined =>
  config.variant === "symbol" && config.spec.type === "custom"
    ? config.spec.key
    : undefined;

// A symbol declares each of these fields even when it draws nothing from it, so they
// paste only between two elements that both use them.
const PASTE_GUARDS: Record<string, (config: Config, lookup: Lookup) => boolean> = {
  ends: takesEnds,
  readout: (config, { specOf }) => takesReadout(config, specOf),
};

const pastes = (
  field: string,
  source: Config,
  target: Config,
  lookup: Lookup,
): boolean => {
  const takes = PASTE_GUARDS[field];
  return takes == null || (takes(source, lookup) && takes(target, lookup));
};

// Two symbols can hide a readout by default and differ, so a readout pastes as it shows
// on the source, with the side of the source.
const readoutOf = (source: Config, target: Config, { specOf }: Lookup): unknown => {
  if (!takesReadout(source, specOf) || !takesReadout(target, specOf))
    return fieldOf(source, "readout");
  const shown = Schematic.Node.showsReadout(source, specOf);
  return Schematic.Node.withReadoutShown(
    { ...target, readout: source.readout },
    specOf,
    shown,
  ).readout;
};

/** @returns the field that holds the main color of the element, if it has one. */
export const mainColorOf = (config: Config): Schematic.MainColorField | undefined =>
  Schematic.MAIN_COLOR_FIELDS.find((f) => has(config, f));

const labelOf = (config: Config): Record<string, unknown> | undefined => {
  const label = fieldOf(config, "label");
  return typeof label === "object" && label != null
    ? (label as Record<string, unknown>)
    : undefined;
};

/** Reads the data type of a channel. Returns undefined when it is not known. */
export type DataTypeOf = (key: channel.Key) => DataType | undefined;

/** Reads the records that a config names by key. */
export interface Lookup {
  dataTypeOf: DataTypeOf;
  /**
   * Reads the unit of a channel. Returns empty text when it has none, and undefined
   * when the channel is deleted.
   */
  unitOf: (key: channel.Key) => string | undefined;
  specOf: Schematic.Node.SpecOf;
}

const UNKNOWN: Lookup = {
  dataTypeOf: () => undefined,
  unitOf: () => "",
  specOf: () => undefined,
};

const rateStateOf = (config: Config) => {
  const state = Schematic.Edge.isConfig(config)
    ? Schematic.Edge.VARIANTS[config.variant].states.find((s) => s.type === "number")
    : config.variant === "symbol" && config.spec.type === "builtin"
      ? Schematic.Node.BUILTINS.get(config.spec.name)?.states.find(
          (s) => s.key === "rate",
        )
      : undefined;
  if (state?.type !== "number" || !("states" in config)) return;
  const binding: schematic.StateBinding = config.states.find(
    (b) => b.key === state.key,
  ) ?? { key: state.key };
  return { state, binding, states: config.states };
};

/** @returns the channel that drives the flow of a line, if one does. */
export const flowChannelOf = (config: Config): channel.Key | undefined => {
  if (!Schematic.Edge.isConfig(config)) return;
  const source = rateStateOf(config)?.binding.source;
  if (source?.type !== "channel" || primitive.isZero(source.key)) return;
  return source.key;
};

/**
 * @returns the editable rate of a line or a built-in pump, if it has one. A line has
 * none while its channel shows as on or off, or has a type that is not known.
 */
export const rateOf = (config: Config, dataTypeOf: DataTypeOf) => {
  const rate = rateStateOf(config);
  if (rate == null) return;
  const channel = flowChannelOf(config);
  if (channel != null) {
    const dataType = dataTypeOf(channel);
    if (dataType == null || Schematic.Flow.showsState(dataType)) return;
  }
  const { state, binding, states } = rate;
  return {
    key: state.key,
    name: state.name,
    channel,
    units: binding.units,
    bounds: binding.bounds ?? state.bounds,
    withBounds: (bounds: closedBounds.ClosedBounds) =>
      Schematic.Node.Form.upsert(states, { ...binding, bounds }),
  };
};

// The fields that a paste of the category from the source sets on the target.
const writes = (
  source: Config,
  target: Config,
  category: Key,
  fitted = false,
  lookup: Lookup = UNKNOWN,
): Array<[string, unknown]> => {
  const out: Array<[string, unknown]> = [];
  // The main colors pair up, so neither pastes by name onto a second color.
  const main = category === "style" ? mainColorOf(target) : undefined;
  const from = category === "style" ? mainColorOf(source) : undefined;
  const { shared, own }: Schematic.TabFields = Schematic.TAB_FIELDS[category];
  for (const f of shared)
    if (
      has(source, f) &&
      has(target, f) &&
      f !== main &&
      f !== from &&
      pastes(f, source, target, lookup)
    )
      out.push([
        f,
        f === "readout" ? readoutOf(source, target, lookup) : fieldOf(source, f),
      ]);
  if (source.variant === target.variant)
    for (const f of own) {
      if (
        !has(target, f) ||
        !Schematic.takesStyle(source, f) ||
        !Schematic.takesStyle(target, f, fitted)
      )
        continue;
      if (f === "scale" && source.variant === "symbol")
        out.push([f, Schematic.Node.clampScale(target, source.scale)]);
      else out.push([f, fieldOf(source, f)]);
    }
  // A tank that takes another shape turns or squares its box, as the shape field does.
  if (category === "style" && source.variant === "tank" && target.variant === "tank")
    if (
      out.some(([field]) => field === "shape") &&
      (source.shape ?? "vertical") !== (target.shape ?? "vertical")
    )
      out.push([
        "dimensions",
        Schematic.Node.vesselBox(target.dimensions, target.shape, source.shape),
      ]);
  if (category === "style") {
    if (main != null && from != null) out.push([main, fieldOf(source, from)]);
    if (Schematic.Edge.isConfig(source) && Schematic.Edge.isConfig(target))
      out.push(["variant", source.variant]);
  }
  if (category === "telemetry") {
    const src = rateOf(source, lookup.dataTypeOf);
    const dst = rateOf(target, lookup.dataTypeOf);
    if (src != null && src.key === dst?.key) {
      // rateOf returns no rate for a deleted channel, so the unit is known here.
      const recordedOf = ({ channel = 0 }: typeof src) => lookup.unitOf(channel) ?? "";
      const { bounds } = Unit.carry(src, recordedOf(src), {
        recorded: recordedOf(dst),
        units: dst.units,
      });
      if (bounds.upper !== dst.bounds.upper)
        out.push(["states", dst.withBounds(bounds)]);
    }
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
      // Each item takes the side of the screen that it has on the source.
      if ("places" in source && "places" in target)
        out.push([
          "places",
          Schematic.Node.Places.reframe(
            source.places,
            Schematic.Node.Places.frameOf(source),
            Schematic.Node.Places.frameOf(target),
          ),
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
 * not have. A color pastes onto the main color of the target. A nominal rate pastes
 * only between two elements that show a rate, and a readout only between two that can
 * show one, as the lookup says. A readout pastes as it shows on the source.
 */
export const paste = (
  source: Config,
  target: Config,
  categories: Key[],
  fitted = false,
  lookup: Lookup = UNKNOWN,
): Config => {
  // Style can change which channels and overrides a line understands.
  if (
    categories.includes("style") &&
    Schematic.Edge.isConfig(source) &&
    Schematic.Edge.isConfig(target)
  )
    target = Schematic.Edge.changeVariant(target, source.variant);
  const next: Record<string, unknown> = { ...target };
  for (const c of categories)
    for (const [field, value] of writes(source, target, c, fitted, lookup))
      if (value === undefined) delete next[field];
      else next[field] = value;
  return schematic.elementConfigZ.parse(next);
};
