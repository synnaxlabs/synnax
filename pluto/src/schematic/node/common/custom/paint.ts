// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color as clientColor, enumeration, schematic } from "@synnaxlabs/client";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { color } from "@synnaxlabs/x";

import { Color } from "@/color";
import { Enumeration } from "@/enumeration";
import { isValve } from "@/schematic/node/common/custom/builtin";
import {
  applies,
  drawn,
  matched,
  type Readings,
} from "@/schematic/node/common/custom/state";

/** Paint is the stroke, fill, and visibility that one look gives a set of shapes. */
export interface Paint {
  /** selectors select the shapes, or the whole drawing when absent. */
  selectors?: string[];
  stroke?: color.Color;
  fill?: color.Color;
  hidden?: boolean;
}

/** PaintContext holds what a look needs to resolve its colors. */
interface PaintContext {
  readings: Readings;
  resolve: (ref: clientColor.Ref) => color.Color | undefined;
  enumerations: ReadonlyMap<enumeration.Key, enumeration.Enumeration>;
  /** nodeColor is the color that `node` paint draws. */
  nodeColor?: color.Color;
  /** defaultColor is what an entry with no color draws in on a node with none. */
  defaultColor: color.Color;
  /** gray returns the gray of the theme that `theme` paint of a role draws. */
  gray: (role: schematic.symbol.GrayRole) => color.Color;
  /** defaulted holds the keys of the states whose node sets their default. */
  defaulted?: ReadonlySet<string>;
  /** stateless holds the keys of the states that the drawing shows no state for. */
  stateless?: ReadonlySet<string>;
}

/** GRAY_ROLE_NAMES holds the name that the Console shows for each gray role. */
export const GRAY_ROLE_NAMES: Record<schematic.symbol.GrayRole, string> = {
  ground: "Ground",
  box: "Box",
  wall: "Wall",
  quiet: "Quiet",
  line: "Line",
  rest: "Rest",
  text: "Text",
  key: "Key",
};

// GRAY_STEPS maps each gray role to its step of the theme's gray scale.
const GRAY_STEPS = {
  ground: "l0",
  box: "l1",
  wall: "l6",
  quiet: "l7",
  line: "l8",
  rest: "l9",
  text: "l10",
  key: "l11",
} as const satisfies Record<
  schematic.symbol.GrayRole,
  keyof theme.Theme["colors"]["gray"]
>;

/** grayOf returns the gray of the theme that `theme` paint of the role draws. */
export const grayOf = (role: schematic.symbol.GrayRole, t: theme.Theme): color.Color =>
  t.colors.gray[GRAY_STEPS[role]];

type Field = "stroke" | "fill";

// Band is how a drawing in a theme shows its paint.
interface Band {
  theme: theme.Theme;
  builtin: boolean;
}

// banded says whether a drawing shows a paint type on a field in the symbol band of the
// theme. Every stroke bands. Only a built-in drawing bands its entry, node, and color
// fills, as the built-in CSS does, so a white fill there is the theme's brightest ink.
const banded = (
  field: Field,
  type: schematic.symbol.Paint["type"],
  builtin: boolean,
): boolean =>
  field === "stroke" ||
  (builtin && (type === "entry" || type === "node" || type === "color"));

const entryColor = (
  state: schematic.symbol.State | undefined,
  ctx: PaintContext,
): color.Color | undefined => {
  if (state?.type !== "enumeration") return undefined;
  const base = ctx.nodeColor ?? ctx.defaultColor;
  if (ctx.stateless?.has(state.key) === true) return base;
  const entries =
    state.enumeration == null
      ? []
      : (ctx.enumerations.get(state.enumeration)?.entries ?? []);
  const value = drawn(state, ctx.readings.get(state.key)?.value);
  const entry =
    entries.find((e) => e.value === value) ??
    entries.find((e) => e.value === state.default);
  const own = entry?.color == null ? undefined : ctx.resolve(entry.color);
  return own ?? base;
};

// The detail lines of built-in symbols draw contrast at 90% opacity. The switch from
// white to black matches --pluto-symbol-contrast.
const contrastColor = (c: color.Color): color.Color => {
  const [l] = color.oklch(c);
  return color.fromOKLCH([l < 0.6 ? 1 : 0, 0, 0, 0.9]);
};

const baseColor = (
  paint: schematic.symbol.Paint,
  states: Map<string, schematic.symbol.State>,
  ctx: PaintContext,
): color.Color | undefined => {
  switch (paint.type) {
    case "color":
      return ctx.resolve(paint.value);
    case "entry":
    case "contrast":
      return entryColor(states.get(paint.state), ctx);
    case "node":
      return ctx.nodeColor;
    case "theme":
      return ctx.gray(paint.role);
  }
};

// resolvePaint returns the color of paint on field as band shows it, or the stored
// color when band is absent.
const resolvePaint = (
  paint: schematic.symbol.Paint | undefined,
  field: Field,
  states: Map<string, schematic.symbol.State>,
  ctx: PaintContext,
  band?: Band,
): color.Color | undefined => {
  if (paint == null) return undefined;
  const c = baseColor(paint, states, ctx);
  if (c == null) return undefined;
  // A gray of the theme is already the gray the theme gives its role.
  if (paint.type === "theme") return c;
  // The default is compared by identity, since a picked gray of its value still bands.
  const show = (f: Field, type: schematic.symbol.Paint["type"]): color.Color =>
    band != null && c !== ctx.defaultColor && banded(f, type, band.builtin)
      ? theme.legible(c, band.theme)
      : c;
  // Contrast reads on the entry color as a fill of the drawing shows it.
  if (paint.type === "contrast") return contrastColor(show("fill", "entry"));
  return show(field, paint.type);
};

/** StatelessParams is what a drawing knows about one of its states. */
export interface StatelessParams {
  /** builtin marks a drawing that ships with Pluto. */
  builtin: boolean;
  /** sourced is whether the state has a source. */
  sourced: boolean;
  /** defaulted is whether the node sets the default of the state. */
  defaulted: boolean;
}

/**
 * @returns whether a drawing shows no state for state: the state of a built-in valve
 * with no source and no default that its node sets. Such a valve draws in its color,
 * with only its medium, whatever color its default entry has.
 */
export const isStateless = (
  state: schematic.symbol.State,
  { builtin, sourced, defaulted }: StatelessParams,
): boolean => builtin && !sourced && !defaulted && isValve(state);

const NONE: ReadonlySet<string> = new Set();

// statelessOf returns the keys of the states that a drawing shows no state for.
const statelessOf = (
  states: schematic.symbol.State[],
  ctx: PaintContext,
  builtin: boolean,
): ReadonlySet<string> => {
  if (!builtin) return NONE;
  return new Set(
    states.flatMap((s) =>
      isStateless(s, {
        builtin,
        sourced: ctx.readings.has(s.key),
        defaulted: ctx.defaulted?.has(s.key) === true,
      })
        ? [s.key]
        : [],
    ),
  );
};

interface ResolvedLook {
  part?: string;
  stroke?: color.Color;
  fill?: color.Color;
  hidden?: boolean;
}

const resolveLooks = (
  spec: Pick<schematic.symbol.Spec, "states" | "looks">,
  ctx: PaintContext,
  band?: Band,
): ResolvedLook[] => {
  const states = new Map(spec.states.map((s) => [s.key, s]));
  const stateless = statelessOf(spec.states, ctx, band?.builtin === true);
  const shown = { ...ctx, stateless };
  return spec.looks
    .filter(
      (look) =>
        (look.when == null || !stateless.has(look.when.state)) &&
        applies(look, states, ctx.readings),
    )
    .map((look) => ({
      part: look.part,
      stroke: resolvePaint(look.stroke, "stroke", states, shown, band),
      fill: resolvePaint(look.fill, "fill", states, shown, band),
      hidden: look.hidden,
    }));
};

// resolvePaints returns the paints of spec as band shows them, in the order that they
// apply.
const resolvePaints = (
  spec: schematic.symbol.Spec,
  ctx: PaintContext,
  band: Band,
): Paint[] => {
  const parts = new Map(spec.parts.map((p) => [p.key, p]));
  return resolveLooks(spec, ctx, band).map(({ part, ...rest }) => ({
    selectors: part == null ? undefined : (parts.get(part)?.selectors ?? []),
    ...rest,
  }));
};

/** Value is a value of a symbol's state that its node draws. */
export interface Value {
  key: string;
  value: number;
  name: string;
}

/** UNNAMED_VALUES are the values of a state with no enumeration. */
export const UNNAMED_VALUES: readonly Value[] = [
  { key: "base", value: 0, name: "Base" },
  { key: "active", value: 1, name: "Active" },
];

const enumerationKeys = (
  spec: Pick<schematic.symbol.Spec, "states"> | undefined,
): enumeration.Key[] =>
  (spec?.states ?? []).flatMap((s) =>
    s.type === "enumeration" && s.enumeration != null ? [s.enumeration] : [],
  );

// colorRefs returns each color that a look of spec or an entry of its states names.
const colorRefs = (
  looks: schematic.symbol.Look[],
  enumerations: Iterable<enumeration.Enumeration>,
): clientColor.Ref[] => [
  ...looks.flatMap(({ stroke, fill }) =>
    [stroke, fill].flatMap((paint) => (paint?.type === "color" ? [paint.value] : [])),
  ),
  ...[...enumerations].flatMap(({ entries }) =>
    entries.flatMap(({ color }) => (color == null ? [] : [color])),
  ),
];

/**
 * @returns the context that resolves the looks of spec, with no readings, or undefined
 * while the enumerations of its states load. An entry with no color draws nodeColor,
 * else the default color of a symbol. An enumeration that fails to load gives its
 * entries no color. The caller renders again only for the named colors of the looks and
 * the entries.
 */
const usePaintContext = (
  spec: Pick<schematic.symbol.Spec, "states" | "looks"> | undefined,
  nodeColor?: color.Crude,
): Omit<PaintContext, "readings"> | undefined => {
  const t = Theming.use();
  const enumerations = useEnumerations(spec);
  const refs = colorRefs(spec?.looks ?? [], enumerations?.values() ?? []);
  const values = Color.useValues(refs);
  if (enumerations == null) return undefined;
  const colors = new Map(refs.map((ref, i) => [ref, values[i]]));
  return {
    resolve: (ref) => colors.get(ref),
    enumerations,
    nodeColor: nodeColor == null ? undefined : color.construct(nodeColor),
    defaultColor: theme.symbolColor(t),
    gray: (role) => grayOf(role, t),
  };
};

// useEnumerations returns the enumerations of the states of spec by key, or undefined
// while they load. An enumeration that fails to load is absent.
const useEnumerations = (
  spec: Pick<schematic.symbol.Spec, "states"> | undefined,
): ReadonlyMap<enumeration.Key, enumeration.Enumeration> | undefined => {
  const keys = enumerationKeys(spec);
  const res = Enumeration.useResultMultiple(keys.length === 0 ? null : { keys });
  if (keys.length > 0 && res.variant === "loading") return undefined;
  return new Map((res.variant === "success" ? res.data : []).map((e) => [e.key, e]));
};

/** Found is what the reading of an enumeration state finds in its enumeration. */
export interface Found {
  /** enumeration is absent on a state that has none, or when it fails to load. */
  enumeration?: enumeration.Enumeration;
  /** entry is the entry that the value selects, or null when no entry matches. It is
   * absent while the state has no data. */
  entry?: enumeration.Entry | null;
}

/**
 * @returns what each enumeration state of spec finds, by the key of the state. It is
 * empty while the enumerations load.
 */
export const useEntries = (
  spec: Pick<schematic.symbol.Spec, "states"> | undefined,
  readings: Readings,
): ReadonlyMap<string, Found> => {
  const enumerations = useEnumerations(spec);
  const found = new Map<string, Found>();
  if (spec == null || enumerations == null) return found;
  for (const state of spec.states) {
    if (state.type !== "enumeration") continue;
    const own =
      state.enumeration == null ? undefined : enumerations.get(state.enumeration);
    const value = readings.get(state.key)?.value ?? NaN;
    if (Number.isNaN(value)) {
      found.set(state.key, { enumeration: own });
      continue;
    }
    const v = matched(state, value);
    const entry = own?.entries.find((e) => e.value === v) ?? null;
    found.set(state.key, { enumeration: own, entry });
  }
  return found;
};

const NO_PAINTS: Paint[] = [];

export interface UsePaintsParams {
  /**
   * nodeColor is the color that `node` paint draws. An entry with no color draws it,
   * else the default color of a symbol.
   */
  nodeColor?: color.Crude;
  /**
   * builtin marks a drawing that ships with Pluto. It bands its entry, node, and color
   * fills, and a valve with no source shows no state unless its node sets its default.
   */
  builtin?: boolean;
  /** defaulted holds the keys of the states whose node sets their default. */
  defaulted?: ReadonlySet<string>;
}

/**
 * @returns the paints of spec at readings as the theme shows them, kept equal across
 * renders until a color that they draw changes, or none while spec loads. It loads the
 * enumerations of the states and the named colors.
 */
export const usePaints = (
  spec: schematic.symbol.Spec | undefined,
  readings: Readings,
  { nodeColor, builtin = false, defaulted }: UsePaintsParams = {},
): Paint[] => {
  const ctx = usePaintContext(spec, nodeColor);
  const t = Theming.use();
  return useMemoDeepEqual(
    spec == null || ctx == null
      ? NO_PAINTS
      : resolvePaints(spec, { ...ctx, readings, defaulted }, { theme: t, builtin }),
  );
};
