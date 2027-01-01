// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { enumeration, schematic } from "@synnaxlabs/client";
import { color, type location, type xy } from "@synnaxlabs/x";

import type { Readings } from "@/schematic/node/common/custom/state";
import { Primitive } from "@/schematic/node/common/primitive";
import { Region } from "@/schematic/node/common/region";

/** ACTIVE is the key of the enumeration state of a family. */
export const ACTIVE = "active";

/** VALUE is the key of the number state of a reading, charge, or position. */
export const VALUE = "value";

/** VALUE_STATES holds the number state of VALUE, from 0 to 100. */
export const VALUE_STATES: schematic.symbol.State[] = [
  { type: "number", key: VALUE, name: "Value", bounds: { lower: 0, upper: 100 } },
];

/** @returns a condition that holds while the active state is value. */
export const whenActive = (value: number): schematic.symbol.Condition => ({
  type: "equals",
  state: ACTIVE,
  values: [value],
});

// The root of each built-in drawing carries its stroke width, so a copy draws as wide.
const STROKE_WIDTH = 2;

interface Family {
  enumeration: enumeration.Key;
  /** commands name the deactivate and activate commands of a family that clicks. */
  commands?: [deactivate: string, activate: string];
}

// The enumeration keys are the Core's built-in enumerations, which never change.
const SWITCH = "d396f0f9-46ba-45a3-b9b5-36fc8b610625";

const FAMILIES = {
  valve: {
    enumeration: "0fdb5bf9-8929-4839-84f4-5bc0cda63344",
    commands: ["Close", "Open"],
  },
  normallyOpenValve: {
    enumeration: "18dd0627-e014-4c38-9fc8-cd077bdf3888",
    commands: ["Open", "Close"],
  },
  pump: {
    enumeration: "21709d6c-c7a8-41ca-89d0-6e946236491e",
    commands: ["Stop", "Start"],
  },
  switch: { enumeration: SWITCH, commands: ["Turn off", "Turn on"] },
  /** contact is a switch that reports its contact, such as a pressure switch, and takes
   * no command. */
  contact: { enumeration: SWITCH },
  light: { enumeration: "ed3c515d-10eb-468a-95bf-15b6204bb5f2" },
} as const satisfies Record<string, Family>;

/**
 * AT_REST maps the enumeration of each family of driven equipment to the value of its
 * entry at rest: a shut valve, or a stopped pump. Equipment whose channel has no data
 * draws at rest.
 */
export const AT_REST: ReadonlyMap<string, number> = new Map([
  [FAMILIES.valve.enumeration, 0],
  [FAMILIES.normallyOpenValve.enumeration, 1],
  [FAMILIES.pump.enumeration, 0],
]);

const BUILTIN_ENUMERATIONS: ReadonlySet<string> = new Set(
  Object.values(FAMILIES).map(({ enumeration }) => enumeration),
);

/**
 * @param state - The state with the bindings of its node.
 * @param own - The same state of the drawing. The default of a node is only a look, so
 * it never says what rest is.
 * @returns the value of an enumeration state at rest: that of its family of equipment,
 * 0 for a built-in switch or light, or the default of the drawing for any other.
 */
export const restOf = (
  { enumeration }: schematic.symbol.EnumerationState,
  own: schematic.symbol.EnumerationState,
): number => {
  if (enumeration == null || !BUILTIN_ENUMERATIONS.has(enumeration)) return own.default;
  return AT_REST.get(enumeration) ?? 0;
};

const VALVES: ReadonlySet<string> = new Set([
  FAMILIES.valve.enumeration,
  FAMILIES.normallyOpenValve.enumeration,
]);

/**
 * @returns whether state reads the enumeration of a built-in valve family. A built-in
 * valve whose state has no source shows no state unless its node sets its default, so
 * it draws in its color with only its medium.
 */
export const isValve = (state: schematic.symbol.State): boolean =>
  state.type === "enumeration" &&
  state.enumeration != null &&
  VALVES.has(state.enumeration);

/**
 * @returns whether the readout of state shows while its node stores no choice. The
 * state of a valve and a rate show. Every other readout hides, such as the state of an
 * on/off pump, whose motion shows it, or of a switch, a contact, a light, or a custom
 * enumeration. state is the drawing's own, so a node that picks another enumeration
 * keeps the default of its drawing.
 */
export const showsReadoutByDefault = (state: schematic.symbol.State): boolean =>
  state.type === "number" || isValve(state);

/** FamilyKey names the states and commands that one kind of equipment shares. */
export type FamilyKey = keyof typeof FAMILIES;

/** NODE paints a part in the color of its symbol. */
export const NODE: schematic.symbol.Paint = { type: "node" };
/** ENTRY paints a part in the color of the active state's current entry. */
export const ENTRY: schematic.symbol.Paint = { type: "entry", state: ACTIVE };
/** LIT paints a lit mark white in the dark theme and black in the light theme. */
export const LIT: schematic.symbol.Paint = {
  type: "color",
  value: { type: "fixed", value: color.construct("#ffffff") },
};

/** STROKE_LOOK strokes the whole drawing with the color of the active entry. */
export const STROKE_LOOK: schematic.symbol.Look = { key: "stroke", stroke: ENTRY };

/**
 * @returns a look that fills part, or the whole drawing when part is absent, with the
 * color of the active entry while the active state is value.
 */
export const createFillLook = (
  value: number,
  part?: string,
): schematic.symbol.Look => ({
  key: part ?? "fill",
  part,
  when: whenActive(value),
  fill: ENTRY,
});

const ACTIVE_LOOKS = [STROKE_LOOK, createFillLook(1)];

/** SOLID marks shapes that fill with the symbol or entry color. */
export const SOLID = "pluto--solid";

/** SOLID_PART selects the shapes that fill with the symbol or entry color. */
export const SOLID_PART: schematic.symbol.Part = {
  key: "solid",
  name: "Solid",
  selectors: [`.${SOLID}`],
};

/** createSolidLook fills the shapes of SOLID_PART. */
export const createSolidLook = (
  fill: schematic.symbol.Paint,
): schematic.symbol.Look => ({
  key: "solid",
  part: SOLID_PART.key,
  fill,
});

/** NODE_STROKE_LOOK strokes the whole drawing with the node color. */
export const NODE_STROKE_LOOK: schematic.symbol.Look = { key: "stroke", stroke: NODE };

/**
 * SOLID_SHAPES fills the `.pluto--solid` shapes of a static drawing with the node
 * color. It keeps the default stroke look.
 */
export const SOLID_SHAPES: Pick<schematic.symbol.Spec, "parts" | "looks"> = {
  parts: [SOLID_PART],
  looks: [NODE_STROKE_LOOK, createSolidLook(NODE)],
};

type Behavior = Pick<
  schematic.symbol.Spec,
  "states" | "commands" | "looks" | "interactions"
>;

const STATIC: Behavior = {
  states: [],
  commands: [],
  looks: [NODE_STROKE_LOOK],
  interactions: [],
};

/**
 * @returns a state that shows the entries of the enumeration of family, reading a
 * value from 0.9 up to 1.1 as its second entry. A built-in with one state keys it
 * "active".
 */
export const createFamilyState = (
  family: FamilyKey,
  key: string = ACTIVE,
  name: string = "State",
): schematic.symbol.EnumerationState => ({
  type: "enumeration",
  key,
  name,
  enumeration: FAMILIES[family].enumeration,
  match: { type: "within", bounds: { lower: 0.9, upper: 1.1 } },
  default: 0,
});

const createBehavior = (key: FamilyKey): Behavior => {
  const family: Family = FAMILIES[key];
  const states = [createFamilyState(key)];
  if (family.commands == null)
    return { ...STATIC, states, looks: [NODE_STROKE_LOOK, createFillLook(1)] };
  const [deactivate, activate] = family.commands;
  return {
    states,
    commands: [
      {
        key: "deactivate",
        name: deactivate,
        state: ACTIVE,
        value: { type: "fixed", value: 0 },
      },
      {
        key: "activate",
        name: activate,
        state: ACTIVE,
        value: { type: "fixed", value: 1 },
      },
    ],
    looks: ACTIVE_LOOKS,
    interactions: [
      { type: "next", key: "click", commands: ["deactivate", "activate"] },
    ],
  };
};

// Selection padding and the outline belong to the built-in. Keep them non-enumerable so
// copying the spec into a custom symbol takes only the symbol data.
const PADDING = Symbol("padding");
const OUTLINE = Symbol("outline");
type Padding = Record<location.Outer, number> & {
  /** A valve keeps its full frame as a drag target while editing. */
  keepFrame?: boolean;
  /** Effects can reach beyond the body, so labels stay outside the full drawing. */
  effects?: boolean;
};
/** Outline is a line round the body of a symbol, in the units of its drawing. */
export interface Outline {
  path: string;
  /** at is where the origin of the path sits in the drawing. */
  at: xy.XY;
  /** selectors match the shapes whose lines the path follows. */
  selectors: string[];
}
// The corners of the box round a symbol that gives no outline.
const BOX_RADIUS = 5;
/** A built-in cycle deforms a part in its own coordinates. A stored spin or move
 * can only transform a part as a whole. */
export interface Cycle {
  /** Seconds over which the speed approaches its target. */
  ease: number;
  /** Turns per second, or undefined to hold the current position. */
  speed: (spec: schematic.symbol.Spec, readings: Readings) => number | undefined;
  mount: (drawing: SVGGElement) => {
    draw: (turns: number) => void;
    restore: () => void;
  };
}

type Builtin = schematic.symbol.Spec & { [PADDING]?: Padding; [OUTLINE]?: Outline };

export const paddingOf = (spec: Builtin): Padding | undefined => spec[PADDING];

/**
 * @returns the outline that spec gives its body, or else the box of its drawing. Null
 * when the markup does not parse.
 */
export const outlineOf = (spec: Builtin): Outline | null => {
  const own = spec[OUTLINE];
  if (own != null) return own;
  const dims = Region.measure(spec.drawing.markup);
  if (dims == null) return null;
  const { left = 0, top = 0, right = 0, bottom = 0 } = paddingOf(spec) ?? {};
  const width = dims.width - left - right;
  const height = dims.height - top - bottom;
  const r = Math.min(BOX_RADIUS, width / 2, height / 2);
  const corner = (x: number, y: number): string => `a${r} ${r} 0 0 1 ${x} ${y}`;
  const path =
    `M${r} 0h${width - 2 * r}${corner(r, r)}v${height - 2 * r}${corner(-r, r)}` +
    `h${2 * r - width}${corner(-r, -r)}v${2 * r - height}${corner(r, -r)}Z`;
  return { path, at: { x: left, y: top }, selectors: [] };
};

export interface BuiltinParams
  extends
    Pick<schematic.symbol.Spec, "handles">,
    Partial<
      Pick<schematic.symbol.Spec, "parts" | "states" | "looks" | "interactions">
    > {
  /** padding is the space in the drawing used only to center it on its pipe. */
  padding?: Padding;
  /** outline is the line round the body. It defaults to the box of the drawing. */
  outline?: Outline;
  /** svg is the markup of the drawing. */
  svg: string;
  /**
   * family gives the symbol its active state, and the commands and click of a family
   * that clicks. Looks default to a fill of the drawing while active, and a stroke in
   * the active entry color for a family that clicks, else in the node color. States,
   * looks, and interactions in the params replace those of the family.
   */
  family?: FamilyKey;
  /** scale is the size of the drawing next to the other built-ins. Defaults to 1. */
  scale?: number;
}

/**
 * @returns the spec of a built-in symbol, with no states and stroked in the node color
 * unless family or the params say otherwise. Its scale is the shrink Primitive.SVG
 * gives a built-in drawing, times the scale in the params.
 */
export const createBuiltin = ({
  svg,
  handles,
  family,
  parts = [],
  scale = 1,
  padding,
  outline,
  ...overrides
}: BuiltinParams): Builtin => {
  const spec: Builtin = {
    drawing: {
      type: "svg",
      markup: svg.replace(/<svg\b/, `<svg stroke-width="${STROKE_WIDTH}"`),
    },
    parts,
    handles,
    ...(family == null ? STATIC : createBehavior(family)),
    ...overrides,
    scale: Primitive.BASE_SCALE * scale,
    strokeScaled: false,
  };
  if (padding != null) Object.defineProperty(spec, PADDING, { value: padding });
  if (outline != null) Object.defineProperty(spec, OUTLINE, { value: outline });
  return spec;
};
