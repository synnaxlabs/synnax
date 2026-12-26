// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { notation, text } from "@synnaxlabs/x";

import { CSS } from "@/css";
import { Cell } from "@/table/cells";
import { type KeyParams, useGetCurrent } from "@/table/queries";
import { Scope } from "@/table/scope";

// The number that a readout leaves room for, as its next value can be wider than the
// one it shows.
const WIDE_NUMBER = -8888.8;
// The room beside the content of each type, in multiples of the base size.
const TEXT_ROOM = 3;
const READOUT_ROOM = 2;
const BUTTON_ROOM = 15;
const UNITS_GAP = 1;
const UNITS_WEIGHT = 400;
// The room for a sparkline beside its number, in px.
const SPARKLINE_ROOM = 120;

type FontOptions = Parameters<typeof theme.fontString>[1];
type Measure = (text: string, options: FontOptions) => number;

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
  const { level, precision, notation: form, units, sparkline } = config;
  const room = READOUT_ROOM * base;
  const name = nameWidth(key);
  if (name != null) return name + room;
  const number = measure(notation.stringifyNumber(WIDE_NUMBER, precision, form), {
    level,
    variant: "numeric",
  });
  if (sparkline.visible)
    return number + room + (sparkline.overlaid ? 0 : SPARKLINE_ROOM);
  if (units === "") return number + room;
  const options = { level: text.downLevel(level), weight: UNITS_WEIGHT };
  return number + UNITS_GAP * base + measure(units, options) + room;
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
    const canvas = document.createElement("canvas").getContext("2d");
    if (current == null || canvas == null) return [];
    const measure: Measure = (value, options) => {
      canvas.font = theme.fontString(t, options);
      return canvas.measureText(value).width;
    };
    return current.columns.flatMap((column, x) => {
      if (!keys.includes(column.key)) return [];
      const widths = current.rows
        .map(({ cells }) => contentWidth(cells[x], t.sizes.base, measure))
        .filter((width) => width != null);
      if (widths.length === 0) return [];
      const size = Math.max(table.MIN_CELL_DIM, Math.ceil(Math.max(...widths)));
      return size === column.size ? [] : [table.resizeCol({ key: column.key, size })];
    });
  };
};

/**
 * @returns a function that lists the actions that fit columns to their content. An
 * empty column keeps its size.
 */
export const useFit = Scope.bindHook(useFitBase);
