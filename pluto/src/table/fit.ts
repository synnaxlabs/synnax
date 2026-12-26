// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import type { Component } from "@synnaxlabs/lyra/component";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { notation, text } from "@synnaxlabs/x";

import { CSS } from "@/css";
import { Cell } from "@/table/cells";
import { type KeyParams, useGetCurrent } from "@/table/queries";
import { Scope } from "@/table/scope";

// The number that a readout leaves room for, as its next value can be wider than the
// one it shows. A column cannot grow, so it is wider than what a schematic starts from.
const WIDE_NUMBER = 8888.8;
// The room beside the content of each type, in multiples of the base size.
const TEXT_ROOM = 3;
const NAME_ROOM = 2;
const BUTTON_ROOM = 15;
const UNITS_GAP = 1;
// The decimals of a readout that sets none.
const DEFAULT_PRECISION = 2;
const UNITS_WEIGHT = 400;
// The room for a sparkline beside its number, in px.
const SPARKLINE_ROOM = 120;

interface FontOptions {
  level: text.Level | Component.Size;
  weight?: text.Weight;
  /** Gives every digit the same width, as a readout draws them. */
  tabular?: boolean;
}

type Measure = (value: string, options: FontOptions) => number;

// measureWith returns a function that measures text in the page. A canvas has no
// tabular digits here, because only the drawing worker loads their face.
const measureWith = (t: theme.ThemeSpec, probe: HTMLElement): Measure => {
  const widths = new Map<string, number>();
  return (value, { level, weight = 400, tabular = false }) => {
    const id = `${level} ${weight} ${tabular} ${value}`;
    const known = widths.get(id);
    if (known != null) return known;
    probe.style.font = theme.fontString(t, { level });
    probe.style.fontWeight = `${weight}`;
    probe.style.fontVariantNumeric = tabular ? "tabular-nums" : "normal";
    probe.textContent = value;
    const { width } = probe.getBoundingClientRect();
    widths.set(id, width);
    return width;
  };
};

// nameWidth returns the width of the state that a readout names, which only the page
// knows.
const nameWidth = (cellKey: string): number | undefined =>
  document.getElementById(cellKey)?.querySelector(`.${CSS.BE("table", "state-name")}`)
    ?.scrollWidth;

const readoutWidth = (
  { key, config }: { key: string; config: Cell.ConfigOf<"readout"> },
  base: number,
  measure: Measure,
): number => {
  const { level, notation: form, units, sparkline } = config;
  const { precision = DEFAULT_PRECISION } = config;
  const name = nameWidth(key);
  if (name != null) return name + NAME_ROOM * base;
  const digits = { level, tabular: true };
  // A readout keeps this room on both sides for the sign. It drops decimals to do so.
  const edge = Math.max(2 * base, Math.ceil(measure("-", digits) + base / 2));
  const number =
    measure(notation.stringifyNumber(WIDE_NUMBER, precision, form), digits) + 2 * edge;
  if (sparkline.visible) return number + (sparkline.overlaid ? 0 : SPARKLINE_ROOM);
  if (units === "") return number;
  const options = { level: text.downLevel(level), weight: UNITS_WEIGHT };
  return number + UNITS_GAP * base + measure(units, options);
};

// contentWidth returns the width in px that shows all of a cell, or undefined for an
// empty one.
const contentWidth = (
  { key, config }: table.Cell,
  base: number,
  measure: Measure,
): number | undefined => {
  if (config.variant === "readout") return readoutWidth({ key, config }, base, measure);
  if (config.variant === "text") {
    const { value, level, weight } = config;
    if (value === "") return undefined;
    return measure(value, { level, weight }) + TEXT_ROOM * base;
  }
  const { minWidth } = Cell.REGISTRY[config.variant];
  if (config.variant !== "button") return minWidth;
  const label = measure(config.label, { level: "small" });
  return Math.max(minWidth ?? 0, label + BUTTON_ROOM * base);
};

const useFitBase = ({ key }: KeyParams): ((columns: string[]) => table.Action[]) => {
  const getCurrent = useGetCurrent({ key });
  const t = Theming.use();
  return (keys) => {
    const current = getCurrent();
    if (current == null) return [];
    const probe = document.createElement("span");
    probe.className = CSS.BE("table", "probe");
    document.body.append(probe);
    const measure = measureWith(t, probe);
    const actions = current.columns.flatMap((column, x) => {
      if (!keys.includes(column.key)) return [];
      const widths = current.rows
        .map(({ cells }) => contentWidth(cells[x], t.sizes.base, measure))
        .filter((width) => width != null);
      if (widths.length === 0) return [];
      const size = Math.max(table.MIN_CELL_DIM, Math.ceil(Math.max(...widths)));
      return size === column.size ? [] : [table.resizeCol({ key: column.key, size })];
    });
    probe.remove();
    return actions;
  };
};

/**
 * @returns a function that lists the actions that fit columns to their content. An
 * empty column keeps its size.
 */
export const useFit = Scope.bindHook(useFitBase);
