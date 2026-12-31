// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  type enumeration,
  type Synnax as Client,
  table,
  type text as clientText,
} from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { type bounds, unique } from "@synnaxlabs/x";

import { CSS } from "@/css";
import { Synnax } from "@/synnax";
import { Cell } from "@/table/cells";
import { useSingleDispatch } from "@/table/dispatch";
import { Merge } from "@/table/merge";
import { useRead } from "@/table/queries";
import { Text } from "@/text";
import { text } from "@/text/aether";
import { Options } from "@/vis/options";
import { value } from "@/vis/value/aether";

// The numbers that a readout leaves room for, as its next value can be wider than the
// one it shows. A column cannot grow, so it is wider than what a schematic starts from.
const WIDE_RANGE: bounds.Bounds = { lower: 0, upper: 9999 };
// The room beside the content of each type, in multiples of the base size.
const TEXT_ROOM = 2 * Cell.SIDE;
const BUTTON_ROOM = 15;
const UNITS_GAP = 1;
// The decimals of a readout that sets none.
const DEFAULT_PRECISION = 2;
// The room for a sparkline beside its number, in px.
const SPARKLINE_ROOM = 120;

interface FontOptions
  extends Pick<text.Look, "size">, Partial<Pick<text.Look, "weight">> {
  /** Gives every digit the same width, as a readout draws them. */
  tabular?: boolean;
}

type Measure = (value: string, options: FontOptions) => number;

/** Reads the size and the weight that a text draws. */
type ReadText = (ref: clientText.Ref) => Pick<text.Look, "size" | "weight">;

const useReadText = (): ReadText => {
  const read = Text.useRead();
  return (ref) => read(ref) ?? text.UNLOADED;
};

// measureWith returns a function that measures text in the page. A canvas has no
// tabular digits here, because only the drawing worker loads their face.
const measureWith = (t: theme.ThemeSpec, probe: HTMLElement): Measure => {
  const widths = new Map<string, number>();
  return (value, { size, weight = 400, tabular = false }) => {
    const id = `${size} ${weight} ${tabular} ${value}`;
    const known = widths.get(id);
    if (known != null) return known;
    probe.style.font = theme.fontString(t, { size });
    probe.style.fontWeight = `${weight}`;
    probe.style.fontVariantNumeric = tabular ? "tabular-nums" : "normal";
    probe.textContent = value;
    const { width } = probe.getBoundingClientRect();
    widths.set(id, width);
    return width;
  };
};

const withMeasure = <R>(t: theme.ThemeSpec, fn: (measure: Measure) => R): R => {
  const probe = document.createElement("span");
  probe.className = CSS.BE("table", "probe");
  document.body.append(probe);
  try {
    return fn(measureWith(t, probe));
  } finally {
    probe.remove();
  }
};

const textWidth = (
  { value, textStyle }: Cell.ConfigOf<"text">,
  {
    theme: { sizes },
    measure,
    readText,
  }: Pick<Context, "theme" | "measure" | "readText">,
): number => measure(value, readText(textStyle)) + TEXT_ROOM * sizes.base;

/** What readouts show that their configs only point at. */
interface References {
  entries: Map<enumeration.Key, enumeration.Entry[]>;
  textChannels: Set<channel.Key>;
}

// A readout draws in the worker, which has its own client, so nothing may have loaded
// these here.
const load = async (
  client: Client,
  configs: table.CellConfig[],
): Promise<References> => {
  const readouts = configs.filter((c) => c.variant === "readout");
  const names = unique.unique(readouts.flatMap((c) => c.enumeration ?? []));
  const [enumerations, channels] = await Promise.all([
    names.length === 0
      ? []
      : client.enumerations.retrieve({ where: { key: { in: names } } }),
    client.channels.retrieve(unique.unique(readouts.map((c) => c.channel))),
  ]);
  return {
    entries: new Map(enumerations.map(({ key, entries }) => [key, entries])),
    textChannels: new Set(
      channels.flatMap(({ key, dataType }) => (dataType.isNumeric ? [] : [key])),
    ),
  };
};

interface Context extends References {
  theme: theme.ThemeSpec;
  measure: Measure;
  readText: ReadText;
  /** The current width of the column. */
  size: number;
}

const readoutWidth = (
  config: Cell.ConfigOf<"readout">,
  {
    theme: { sizes },
    measure,
    readText,
    entries,
    textChannels,
    size: current,
  }: Context,
): number => {
  const { textStyle, notation, units, sparkline } = config;
  const { precision = DEFAULT_PRECISION } = config;
  const { size, weight } = readText(textStyle);
  const digits = { size, weight, tabular: true };
  // A readout that names its states leaves room for the longest name.
  const names = entries.get(config.enumeration ?? "") ?? [];
  if (names.length > 0) {
    const widths = names.map((e) => measure(Options.optionName(e), digits));
    return Math.max(...widths) + TEXT_ROOM * sizes.base;
  }
  // The next text can have any length, so the column never gets narrower.
  if (textChannels.has(config.channel)) return current;
  // A readout keeps this room on both sides for the sign. It drops decimals to do so.
  const edge = value.groupEdge({
    base: sizes.base,
    fontHeight: size,
    signWidth: measure("-", digits),
  });
  const widest = value.widestOf(precision, notation, WIDE_RANGE);
  const number = measure(widest, digits) + 2 * edge;
  if (sparkline.visible) return number + (sparkline.overlaid ? 0 : SPARKLINE_ROOM);
  if (units === "") return number;
  return number + UNITS_GAP * sizes.base + measure(units, value.unitsLook(size));
};

// contentWidth returns the width in px that shows all of a cell, or undefined for an
// empty one.
const contentWidth = (
  config: table.CellConfig,
  context: Context,
): number | undefined => {
  if (config.variant === "readout") return readoutWidth(config, context);
  const { measure } = context;
  const { base } = context.theme.sizes;
  if (config.variant === "text")
    return config.value === "" ? undefined : textWidth(config, context);
  const { minWidth } = Cell.REGISTRY[config.variant];
  if (config.variant !== "button") return minWidth;
  const label = measure(config.label, { size: theme.fontSize(context.theme, "small") });
  return Math.max(minWidth ?? 0, label + BUTTON_ROOM * base);
};

// cellsIn leaves out a cell that is merged over several columns, as no one of them has
// to be as wide as its content.
const cellsIn = (t: table.Table, keys: string[]): table.CellConfig[] => {
  const merges = Merge.mergesOf(t);
  const isWide = (cell: string): boolean => {
    const merged = merges.get(cell);
    return merged != null && merged.start.x !== merged.end.x;
  };
  return t.columns.flatMap(({ key }, x) =>
    keys.includes(key)
      ? t.rows.flatMap(({ cells }) => (isWide(cells[x].key) ? [] : [cells[x].config]))
      : [],
  );
};

/**
 * @returns a function that fits the columns with the given keys to their content. An
 * empty column keeps its size.
 */
export const useFit = (): ((columns: string[]) => void) => {
  const getCurrent = useRead();
  const dispatch = useSingleDispatch();
  const client = Synnax.use();
  const t = Theming.use();
  const readText = useReadText();
  const handleError = Status.useErrorHandler();

  const fit = async (keys: string[]): Promise<void> => {
    const before = getCurrent();
    if (client == null || before == null) return;
    const references = await load(client, cellsIn(before, keys));
    // The table can change while the references load.
    const current = getCurrent();
    if (current == null) return;
    const actions = withMeasure(t, (measure) =>
      current.columns.flatMap(({ key, size }) => {
        if (!keys.includes(key)) return [];
        const context = { ...references, theme: t, measure, readText, size };
        const widths = cellsIn(current, [key])
          .map((config) => contentWidth(config, context))
          .filter((width) => width != null);
        if (widths.length === 0) return [];
        const next = Math.max(table.MIN_CELL_DIM, Math.ceil(Math.max(...widths)));
        return next === size ? [] : [table.resizeCol({ key, size: next })];
      }),
    );
    if (actions.length > 0) dispatch(actions);
  };

  return (keys) => handleError(async () => await fit(keys), "Failed to fit columns");
};

/** @returns a function that measures the width in px that a column needs for text. */
export const useTextWidth = (): ((config: Cell.ConfigOf<"text">) => number) => {
  const t = Theming.use();
  const readText = useReadText();
  return (config) =>
    withMeasure(t, (measure) =>
      Math.ceil(textWidth(config, { theme: t, measure, readText })),
    );
};
