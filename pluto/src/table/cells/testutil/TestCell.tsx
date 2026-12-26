// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import { box, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Cell } from "@/table/cells";

export interface TestCellProps extends Partial<Omit<Cell.CellProps, "children">> {
  config: Partial<table.CellConfig> & Pick<table.CellConfig, "variant">;
  editable?: boolean;
}

/** Renders a cell with its content, as a row of the table does. */
export const TestCell = ({
  config,
  editable = false,
  cellKey = "c1",
  box: b = box.construct(xy.ZERO, 100, 20),
  shift = xy.ZERO,
  selected = false,
  onSelect = () => {},
  ...rest
}: TestCellProps): ReactElement => {
  const { Content, schema } = Cell.resolveSpec(config.variant);
  return (
    <Cell.Editable value={editable}>
      <Cell.Cell
        cellKey={cellKey}
        box={b}
        shift={shift}
        selected={selected}
        onSelect={onSelect}
        {...rest}
      >
        <Content
          cellKey={cellKey}
          box={b}
          onChange={() => {}}
          {...rest}
          {...schema.parse(config)}
        />
      </Cell.Cell>
    </Cell.Editable>
  );
};
