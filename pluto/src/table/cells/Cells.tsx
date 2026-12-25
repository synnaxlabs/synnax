// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/cells/Cells.css";

import { table } from "@synnaxlabs/client";
import { Text as BaseText } from "@synnaxlabs/lyra/text";
import { type border, type box, color } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Cell as Base } from "@/table/cells/Cell";

export const textConfigZ = table.textCellConfigZ;
export type TextConfig = table.TextCellConfig;

export type CellProps<C extends table.CellConfig = table.CellConfig> = C & {
  cellKey: string;
  box: box.Box;
  /**
   * Rounding of the cell's corners in px. Only cells at the table's outer corners
   * round.
   */
  borderRadius?: border.CrudeRadius;
  selected: boolean;
  /** Whether the cell can take the current drag. */
  droppable?: boolean;
  /** Whether a drag that the cell can take is over it. */
  dragOver?: boolean;
  editable: boolean;
  onSelect: (key: string, ev: React.MouseEvent) => void;
  onChange: (config: C) => void;
};

export const Text = ({
  cellKey,
  onChange,
  value = "",
  selected,
  droppable,
  dragOver,
  editable,
  onSelect,
  box: b,
  align = "center",
  level = "h5",
  weight = 400,
  fillColor,
  textColor,
}: CellProps<TextConfig>): ReactElement => {
  const resolve = Color.useResolve();
  const fill = resolve(fillColor);
  const text = resolve(textColor);
  const handleValueChange = (value: string) =>
    onChange({ variant: "text", value, level, weight, align, fillColor, textColor });
  const cellStyle = { backgroundColor: color.cssString(fill) };
  const editableStyle = { justifyContent: align };
  return (
    <Base
      cellKey={cellKey}
      box={b}
      selected={selected}
      droppable={droppable}
      dragOver={dragOver}
      onSelect={onSelect}
      style={cellStyle}
      className={CSS.BEM("table", "cell", "text")}
    >
      <BaseText.Editable
        level={level}
        value={value}
        weight={weight}
        color={text == null ? undefined : color.cssString(text)}
        onChange={handleValueChange}
        style={editableStyle}
        allowDoubleClick={editable}
        allowEmpty
        outline={false}
      />
    </Base>
  );
};
