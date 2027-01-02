// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color as clientColor, schematic } from "@synnaxlabs/client";
import type { theme } from "@synnaxlabs/lyra/theme";
import type { color } from "@synnaxlabs/x";

import { Edge } from "@/schematic/edge";
import { Node } from "@/schematic/node";
import { hasSetting, scalable } from "@/schematic/node/builtins";
import type { Properties } from "@/vis/properties";

export const elementConfigZ = schematic.elementConfigZ;
export type ElementConfig = schematic.ElementConfig;

export const ELEMENT_REGISTRY = { ...Node.REGISTRY, ...Edge.REGISTRY };

const DEFAULT_COLOR_FALLBACKS: Required<Node.ColorFallbacks> = {
  barColor: Node.Form.defaultFallback,
  fillColor: Node.Form.noFillFallback,
  strokeColor: Node.Form.defaultFallback,
  textColor: Node.Form.textFallback,
};

/**
 * @returns the color an element of the variant paints while its color at key is
 * absent.
 */
export const colorFallback = (
  key: Node.ColorKey,
  variant: schematic.ElementConfigType,
  theme: theme.Theme,
  series: color.Color[],
): color.Color =>
  (ELEMENT_REGISTRY[variant].colorFallbacks?.[key] ?? DEFAULT_COLOR_FALLBACKS[key])(
    theme,
    series,
  );

const CUSTOM_NAME = "Custom symbol";
// The name of a container that has no name of its own.
const CONTAINER_NAME = "Container";

// A symbol with its label inside, such as an instrument bubble, starts with an example
// tag as its name, so its toolbar name says what it is.
const builtinKindOf = (ref: schematic.symbol.BuiltinRef): string => {
  const { labelInside, name, label = name } = Node.definitionOf(ref) ?? {};
  return (labelInside === true ? name : label) ?? ref.name;
};

const kindNameOf = (config: schematic.NodeConfig): string => {
  if (config.variant === "symbol")
    return config.spec.type === "builtin" ? builtinKindOf(config.spec) : CUSTOM_NAME;
  if (Node.GroupBox.isContainer(config)) return CONTAINER_NAME;
  return Node.resolveSpec(config.variant).name;
};

/**
 * @returns what to call a node: its name, else the text of a text box, else the name of
 * what it draws. The result has no whitespace at its ends and is never blank.
 */
export const nameOf = ({
  name,
  config,
}: Pick<schematic.Node, "name" | "config">): string => {
  const trimmed = name.trim();
  if (trimmed !== "") return trimmed;
  const text = config.variant === "text_box" ? config.value.trim() : "";
  return text !== "" ? text : kindNameOf(config);
};

/**
 * @returns what to call a line: its name, else the names of the nodes that it joins,
 * else the name of its kind.
 */
export const lineNameOf = (
  { name, config }: Pick<schematic.Edge, "name" | "config">,
  source?: schematic.Node,
  target?: schematic.Node,
): string => {
  if (name !== "") return name;
  if (source == null || target == null) return Edge.resolveSpec(config.variant).name;
  return `${nameOf(source)} to ${nameOf(target)}`;
};

/** @returns the action that sets the name of a node or a line. */
export const renameElement = (
  field: schematic.ElementField,
  key: string,
  name: string,
): schematic.Action => schematic.set({ path: [field, key, "name"], value: name });

type FieldOf<C> = C extends unknown ? Exclude<keyof C, "variant"> : never;

/** A top-level field of the config of some kind of element. */
export type ConfigField = FieldOf<ElementConfig>;

/** Every field that holds a color. */
export const COLOR_FIELDS = [
  "strokeColor",
  "fillColor",
  "textColor",
  "levelColor",
  "barColor",
  "color",
] as const satisfies readonly ConfigField[];

/**
 * The fields that hold the color that tells what an element is, in order of preference:
 * a symbol's color, then the color of a gauge, a stroke, a fill, and a text color.
 */
export const MAIN_COLOR_FIELDS = [
  "color",
  "barColor",
  "strokeColor",
  "fillColor",
  "textColor",
] as const satisfies readonly (typeof COLOR_FIELDS)[number][];

/** A field that can hold the main color of an element. */
export type MainColorField = (typeof MAIN_COLOR_FIELDS)[number];

/** The fields of one Properties tab. */
export interface TabFields {
  /** Fields that mean the same thing in every kind of element. */
  shared: readonly ConfigField[];
  /** Fields whose meaning depends on the kind of element. */
  own: readonly ConfigField[];
}

/**
 * inheritedColor returns the color of a pipe drawn out of a symbol with config, or
 * undefined when the symbol names no stroke.
 */
export const inheritedColor = (config?: ElementConfig): clientColor.Ref | undefined =>
  config != null && "strokeColor" in config ? config.strokeColor : undefined;

/** The schema is shared across symbols. Paste only fields the drawing uses. */
export const takesStyle = (
  config: ElementConfig,
  field: ConfigField,
  fitted = false,
): boolean => {
  if (field === "scale" && config.variant === "symbol") return scalable(config, fitted);
  if (field === "jacketCoverage") return Node.Tank.isJacket(config);
  if (Node.Tank.isJacket(config))
    return (
      field !== "shape" &&
      field !== "heads" &&
      field !== "supports" &&
      field !== "borderRadius"
    );
  const setting = Node.Custom.SETTINGS.find((key) => key === field);
  return (
    setting == null || (config.variant === "symbol" && hasSetting(config.spec, setting))
  );
};

/**
 * The fields of the Properties tabs that edit an element's config. The Label tab edits
 * the fields inside label, so it has none here. A tab's fields include the ones that
 * only the form of one element shows, such as rollingAverage: a paste of a tab copies
 * all of them, so that the target looks and reads as the source does.
 */
export const TAB_FIELDS = {
  style: {
    shared: [...COLOR_FIELDS, "strokeWidth", "ends"],
    own: [
      "scale",
      ...Node.Custom.SETTINGS,
      "jacketCoverage",
      "borderRadius",
      "shape",
      "heads",
      "supports",
      "textStyle",
      "size",
      "barWidth",
      "redlineWidth",
      "levelHidden",
      "readoutHidden",
      "readoutVisible",
      "scaleHidden",
      "scaleVisible",
      "scaleSide",
      "ticksHidden",
    ],
  },
  telemetry: {
    shared: ["stalenessTimeout", "precision", "notation", "rollingAverage", "readout"],
    own: [],
  },
  control: { shared: ["control"], own: [] },
  label: { shared: [], own: [] },
} as const satisfies Partial<Record<Properties.TabKey, TabFields>>;
