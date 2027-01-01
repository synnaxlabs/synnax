// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Table } from "@synnaxlabs/pluto";
import { type ReactElement, useRef } from "react";

import { equalize, useExtent } from "@/feature/table/extent";
import type { SelectionProps } from "@/feature/table/Format";
import { useMergeCells } from "@/feature/table/useMergeCells";
import { MultiEdit } from "@/platform/multiedit";

// A twentieth of the default drag speed sideways, and a quarter of it up or down.
const DRAG_SCALE = { x: 0.5, y: 0.25 };

interface SizeFieldProps {
  label: string;
  /** What the sizes belong to, in the plural. */
  noun: string;
  EqualIcon: Icon.FC;
  items: Table.Sized[];
  /** Fits the sizes to the content. When absent, the field has no button for it. */
  onFit?: () => void;
  onChange: (sizes: Table.Sized[]) => void;
}

/**
 * Edits the sizes of rows or columns. A typed size goes to all of them. A drag moves
 * each one by the same amount, so different sizes stay different.
 */
const SizeField = ({
  label,
  noun,
  EqualIcon,
  items,
  onFit,
  onChange,
}: SizeFieldProps): ReactElement => {
  const shown = MultiEdit.common(items.map(({ size }) => Math.round(size)));
  const dragRef = useRef<{ from: number; items: Table.Sized[] } | null>(null);
  const handleChange = (value: number): void => {
    const drag = dragRef.current;
    if (drag == null) {
      onChange(items.map(({ key }) => ({ key, size: value })));
      return;
    }
    const by = value - drag.from;
    onChange(drag.items.map(({ key, size }) => ({ key, size: size + by })));
  };
  const several = items.length > 1;
  return (
    <Input.Item label={label} padHelpText={false}>
      <Flex.Box pack>
        <Button.Button
          tooltip={several ? `Make ${noun} equal` : `Select two or more ${noun}`}
          aria-label={`Make ${noun} equal`}
          disabled={!several}
          onClick={() => onChange(equalize(items))}
        >
          <EqualIcon />
        </Button.Button>
        <Input.Numeric
          aria-label={label}
          value={shown}
          placeholder="Mixed"
          onChange={handleChange}
          onDragStart={() => {
            dragRef.current = { from: shown ?? 0, items };
          }}
          onDragEnd={() => {
            dragRef.current = null;
          }}
          endContent="px"
          // The Core and the client keep the smallest size. A bound here would move a
          // drag from Mixed, which starts at zero.
          integer
          dragScale={DRAG_SCALE}
        />
        {onFit != null && (
          <Button.Button
            tooltip="Fit to content"
            aria-label={`Fit ${noun} to content`}
            onClick={onFit}
          >
            <Icon.AutoFitWidth />
          </Button.Button>
        )}
      </Flex.Box>
    </Input.Item>
  );
};

const MergeField = ({ cellKeys }: SelectionProps): ReactElement => {
  const { canMerge, canUnmerge, merge, unmerge } = useMergeCells(cellKeys);
  return (
    <Input.Item label="Cells" padHelpText={false}>
      <Flex.Box pack>
        <Button.Button
          tooltip={canMerge ? "Merge cells" : "Select a block of cells to merge"}
          aria-label="Merge cells"
          disabled={!canMerge}
          onClick={merge}
        >
          <Icon.MergeCells />
        </Button.Button>
        <Button.Button
          tooltip={canUnmerge ? "Unmerge cells" : "Select a merged cell to unmerge"}
          aria-label="Unmerge cells"
          disabled={!canUnmerge}
          onClick={unmerge}
        >
          <Icon.UnmergeCells />
        </Button.Button>
      </Flex.Box>
    </Input.Item>
  );
};

/**
 * Edits the sizes of the rows and columns that hold the cells, and merges the cells.
 */
export const SizeSection = ({ cellKeys }: SelectionProps): ReactElement => {
  const { rows, columns } = useExtent(cellKeys);
  const dispatch = Table.useSingleDispatch();
  const fit = Table.useFit();
  const handleFit = (): void => fit(columns.map(({ key }) => key));
  return (
    <Form.Section title="Size">
      <SizeField
        label="Column width"
        noun="columns"
        EqualIcon={Icon.Distribute.X}
        items={columns}
        onFit={handleFit}
        onChange={(sizes) => dispatch(sizes.map(table.resizeCol))}
      />
      <SizeField
        label="Row height"
        noun="rows"
        EqualIcon={Icon.Distribute.Y}
        items={rows}
        onChange={(sizes) => dispatch(sizes.map(table.resizeRow))}
      />
      <MergeField cellKeys={cellKeys} />
    </Form.Section>
  );
};
