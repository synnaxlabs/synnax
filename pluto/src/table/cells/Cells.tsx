// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/cells/Cells.css";

import type { table } from "@synnaxlabs/client";
import { Text as BaseText } from "@synnaxlabs/lyra/text";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { type border, box, color, location } from "@synnaxlabs/x";
import type { MouseEvent, ReactElement } from "react";

import { Color } from "@/color";
import { Content } from "@/table/cells/Cell";
import { useEditable } from "@/table/cells/editable";
import { FLEX, middleOf } from "@/table/cells/place";

/** What the table gives the content of a cell, beside its config. */
export type VariantProps<C extends table.CellConfig = table.CellConfig> = C & {
  cellKey: string;
  box: box.Box;
  /**
   * Rounding of the cell's corners in px. Only cells at the table's outer corners
   * round.
   */
  borderRadius?: border.CrudeRadius;
  /** The color behind the content. */
  fill?: color.Color;
  /**
   * Where the content goes, or undefined for its default place. A control fills its
   * cell instead.
   */
  align?: location.XY;
  /** The height that the line on the bottom edge takes from the cell. */
  bottomInset?: number;
  onChange: (config: C) => void;
};

/** @returns the DOM id of the text of a cell, which an edit in place starts from. */
export const textID = (cellKey: string): string => `${cellKey}-text`;

export const Text = ({
  cellKey,
  onChange,
  value,
  level,
  weight,
  box: b,
  align: place = location.CENTER,
  fill,
  textColor,
}: VariantProps<table.TextCellConfig>): ReactElement => {
  const editable = useEditable();
  const resolve = Color.useResolve();
  const t = Theming.use();
  const text = resolve(textColor) ?? theme.textOn(t, t.colors.text, fill);
  const handleValueChange = (value: string) =>
    onChange({ variant: "text", value, level, weight, textColor });
  const { size, lineHeight } = t.typography[level];
  const { base } = t.sizes;
  const height = box.height(b);
  const middle = middleOf(t, { place, height, size: size * base });
  // A line taller than the cell takes the height of the cell, so its text stays in the
  // middle.
  const line = Math.min(lineHeight * base, height);
  // The first line of text at the top, or the last one at the bottom, is level with a
  // number there.
  const inset =
    place.y === "center"
      ? 0
      : Math.max(0, Math.min(middle, height - middle) - line / 2);
  const lines = Math.floor((height - inset) / line);
  const cut = lines > 1 ? { lineClamp: lines } : { overflow: "fade" as const };
  const handleDoubleClick = ({ currentTarget }: MouseEvent): void => {
    if (editable) BaseText.edit(textID(cellKey), currentTarget);
  };
  return (
    <Content
      kind="text"
      style={{ alignItems: FLEX[place.y] }}
      onDoubleClick={handleDoubleClick}
    >
      <BaseText.Editable
        id={textID(cellKey)}
        level={level}
        value={value}
        weight={weight}
        color={color.cssString(text)}
        onChange={handleValueChange}
        style={{
          // Cut text shows its start, wherever it is.
          justifyContent: `safe ${FLEX[place.x]}`,
          textAlign: place.x,
          lineHeight: `${line}px`,
          minHeight: line,
          marginTop: place.y === "top" ? inset : 0,
          marginBottom: place.y === "bottom" ? inset : 0,
        }}
        {...cut}
        allowDoubleClick={false}
        allowEmpty
        outline={false}
      />
    </Content>
  );
};
