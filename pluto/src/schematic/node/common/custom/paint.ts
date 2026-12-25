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
import { bounds, color } from "@synnaxlabs/x";

import { Color } from "@/color";
import { Enumeration } from "@/enumeration";
import { AT_REST, isValve } from "@/schematic/node/common/custom/builtin";
import { Options } from "@/schematic/node/common/options";

/** Paint is the stroke, fill, and visibility that one look gives a set of shapes. */
export interface Paint {
  /** selectors select the shapes, or the whole drawing when absent. */
  selectors?: string[];
  stroke?: color.Color;
  fill?: color.Color;
  hidden?: boolean;
}

/**
 * StateValues is the value of every state of a symbol, or the value of each state by
 * its key. A state with no value in the map has no source, and a NaN value is a source
 * with no data. Both read the default entry, or the lower bound of a number state.
 */
export type StateValues = number | ReadonlyMap<string, number>;

/** PaintContext holds what a look needs to resolve its colors. */
export interface PaintContext {
  /** value is the value of the states of the symbol. */
  value: StateValues;
  resolve: (ref: clientColor.Ref) => color.Color | undefined;
  enumerations: ReadonlyMap<enumeration.Key, enumeration.Enumeration>;
  /** nodeColor is the color that `node` paint draws. */
  nodeColor?: color.Color;
  /** defaultEntryColor is the color of an entry that has no color. */
  defaultEntryColor: color.Color;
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

/**
 * @returns the value of the state after its match. A number state with no value, or a
 * NaN value, reads its lower bound. An enumeration state with no value, or a NaN value,
 * reads its default entry, which needs no match.
 */
export const matched = (state: schematic.symbol.State, value: StateValues): number => {
  const v = typeof value === "number" ? value : value.get(state.key);
  if (v == null || Number.isNaN(v))
    return state.type === "enumeration" ? state.default : state.bounds.lower;
  if (state.type !== "enumeration" || state.match.type === "exact") return v;
  const { lower, upper } = state.match.bounds;
  return v >= lower && v < upper ? 1 : 0;
};

/**
 * @returns the value that state draws at value. Driven equipment whose channel has no
 * data draws at rest, in the looks of its rest entry. Any other state draws its match.
 */
export const drawn = (state: schematic.symbol.State, value: StateValues): number => {
  const rest =
    state.type === "enumeration" && state.enumeration != null
      ? AT_REST.get(state.enumeration)
      : undefined;
  const v = typeof value === "number" ? value : value.get(state.key);
  return rest != null && v != null && Number.isNaN(v) ? rest : matched(state, value);
};

// sourced says whether state has a source in value. A number is the value of every
// state.
const sourced = (state: schematic.symbol.State, value: StateValues): boolean =>
  typeof value === "number" || value.has(state.key);

const entryColor = (
  state: schematic.symbol.State | undefined,
  ctx: PaintContext,
): color.Color | undefined => {
  if (state?.type !== "enumeration") return undefined;
  if (ctx.stateless?.has(state.key) === true) return ctx.defaultEntryColor;
  const entries =
    state.enumeration == null
      ? []
      : (ctx.enumerations.get(state.enumeration)?.entries ?? []);
  const value = drawn(state, ctx.value);
  const entry =
    entries.find((e) => e.value === value) ??
    entries.find((e) => e.value === state.default);
  const own = entry?.color == null ? undefined : ctx.resolve(entry.color);
  return own ?? ctx.defaultEntryColor;
};

// The detail lines of built-in symbols draw contrast at 90% opacity. The steep ramp
// matches --pluto-symbol-contrast.
const contrastColor = (c: color.Color): color.Color => {
  const [l] = color.oklch(c);
  return color.fromOKLCH([bounds.clamp(bounds.DECIMAL, (0.6 - l) * 100), 0, 0, 0.9]);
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
  const show = (f: Field, type: schematic.symbol.Paint["type"]): color.Color =>
    band != null && banded(f, type, band.builtin) ? theme.legible(c, band.theme) : c;
  // Contrast reads on the entry color as a fill of the drawing shows it.
  if (paint.type === "contrast") return contrastColor(show("fill", "entry"));
  return show(field, paint.type);
};

/**
 * @returns whether look applies when the states of a symbol are at value. A look on a
 * state that states lacks never applies.
 */
export const applies = (
  look: schematic.symbol.Look,
  states: ReadonlyMap<string, schematic.symbol.State>,
  value: StateValues,
): boolean => {
  if (look.when == null) return true;
  const state = states.get(look.when.state);
  return state != null && look.when.values.includes(drawn(state, value));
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
 * with no source and no default that its node sets. Such a valve draws hollow in its
 * color, whatever color its default entry has.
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
        sourced: sourced(s, ctx.value),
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
        applies(look, states, ctx.value),
    )
    .map((look) => ({
      part: look.part,
      stroke: resolvePaint(look.stroke, "stroke", states, shown, band),
      fill: resolvePaint(look.fill, "fill", states, shown, band),
      hidden: look.hidden,
    }));
};

// resolvePaints returns the paints of spec at ctx.value as band shows them, in the
// order that they apply.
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

/**
 * @returns the context that resolves the looks of spec, with no value, or undefined
 * while the enumerations of its states load. An entry with no color draws nodeColor,
 * else the theme gray. An enumeration that fails to load gives its entries no color.
 */
const usePaintContext = (
  spec: Pick<schematic.symbol.Spec, "states"> | undefined,
  nodeColor?: color.Crude,
): Omit<PaintContext, "value"> | undefined => {
  const resolve = Color.useResolve();
  const t = Theming.use();
  const enumerations = useEnumerations(spec);
  if (enumerations == null) return undefined;
  const node = nodeColor == null ? undefined : color.construct(nodeColor);
  return {
    resolve,
    enumerations,
    nodeColor: node,
    defaultEntryColor: node ?? t.colors.gray.l11,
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

// useMatchedEntries returns the entry of its enumeration that the value of each state
// matches, or undefined for a state that matches none. It leaves out a state with no
// value, and returns nothing while the enumerations load.
const useMatchedEntries = (
  spec: Pick<schematic.symbol.Spec, "states"> | undefined,
  value: StateValues,
): (enumeration.Entry | undefined)[] => {
  const enumerations = useEnumerations(spec);
  if (spec == null || enumerations == null || typeof value === "number") return [];
  return spec.states.flatMap((state) => {
    if (state.type !== "enumeration" || state.enumeration == null) return [];
    if (!value.has(state.key)) return [];
    const loaded = enumerations.get(state.enumeration);
    if (loaded == null) return [];
    const v = matched(state, value);
    return [loaded.entries.find((e) => e.value === v)];
  });
};

/**
 * @returns whether a state that has a value in value and a loaded enumeration finds no
 * entry of that enumeration after its match. It is false while the enumerations load.
 */
export const useUnmatched = (
  spec: Pick<schematic.symbol.Spec, "states"> | undefined,
  value: StateValues,
): boolean => useMatchedEntries(spec, value).some((entry) => entry == null);

/**
 * @returns whether a state that has a value in value finds an entry that is marked
 * abnormal after its match. It is false while the enumerations load.
 */
export const useAbnormal = (
  spec: Pick<schematic.symbol.Spec, "states"> | undefined,
  value: StateValues,
): boolean => useMatchedEntries(spec, value).some((entry) => entry?.abnormal === true);

/** What a readout of a state shows. */
export interface EntryNames {
  /**
   * The name of the entry that the value selects, or null when none matches. Blank with
   * no state, with no data, and while the enumeration loads.
   */
  name: string | null;
  /** The names of every entry of the enumeration. Empty while it loads. */
  names: string[];
}

const NO_NAMES: EntryNames = { name: "", names: [] };

/** Returns the names that the enumeration of state gives a readout. */
export const useEntryNames = (
  state: schematic.symbol.State | undefined,
  value: StateValues,
): EntryNames => {
  const enumerations = useEnumerations(state == null ? undefined : { states: [state] });
  if (state?.type !== "enumeration" || enumerations == null) return NO_NAMES;
  const entries =
    (state.enumeration == null
      ? undefined
      : enumerations.get(state.enumeration)?.entries) ?? [];
  const names = entries.map(Options.optionName);
  const v = typeof value === "number" ? value : value.get(state.key);
  if (v == null || Number.isNaN(v)) return { name: "", names };
  const selected = matched(state, value);
  const entry = entries.find((e) => e.value === selected);
  return { name: entry == null ? null : Options.optionName(entry), names };
};

const NO_PAINTS: Paint[] = [];

export interface UsePaintsParams {
  /**
   * nodeColor is the color that `node` paint draws. An entry with no color draws it,
   * else the theme gray.
   */
  nodeColor?: color.Crude;
  /**
   * builtin marks a drawing that ships with Pluto. It bands its entry, node, and color
   * fills, and a valve with no source draws hollow unless its node sets its default.
   */
  builtin?: boolean;
  /** defaulted holds the keys of the states whose node sets their default. */
  defaulted?: ReadonlySet<string>;
}

/**
 * @returns the paints of spec at value as the theme shows them, kept equal across
 * renders until a color that they draw changes, or none while spec loads. It loads the
 * enumerations of the states and the named colors.
 */
export const usePaints = (
  spec: schematic.symbol.Spec | undefined,
  value: StateValues,
  { nodeColor, builtin = false, defaulted }: UsePaintsParams = {},
): Paint[] => {
  const ctx = usePaintContext(spec, nodeColor);
  const t = Theming.use();
  return useMemoDeepEqual(
    spec == null || ctx == null
      ? NO_PAINTS
      : resolvePaints(spec, { ...ctx, value, defaulted }, { theme: t, builtin }),
  );
};
