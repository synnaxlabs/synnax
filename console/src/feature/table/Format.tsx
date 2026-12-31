// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, table } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Divider } from "@synnaxlabs/lyra/divider";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Table } from "@synnaxlabs/pluto";
import { color as xcolor, type location } from "@synnaxlabs/x";
import { Fragment, type ReactElement, useState } from "react";

import { ALIGN_X, ALIGN_Y } from "@/feature/table/align";
import { MultiEdit } from "@/platform/multiedit";

export interface SelectionProps {
  /** The keys of the cells to edit. */
  cellKeys: string[];
}

/** Edits the fill behind the cells. */
export const FillField = ({ cellKeys }: SelectionProps): ReactElement => {
  const rows = Table.useFormats();
  const dispatch = Table.useSingleDispatch();
  const keys = new Set(cellKeys);
  const values = rows
    .flatMap(({ cells }) => cells)
    .filter(({ key }) => keys.has(key))
    .map(({ fillColor }) => ({ value: fillColor, fallback: xcolor.TRANSPARENT }));
  return (
    <MultiEdit.ColorField
      label="Fill"
      values={values}
      onChange={(fill) => dispatch(Table.setFillColor(rows, cellKeys, fill))}
    />
  );
};

/** Edits where the cells show their content. Renders nothing for controls alone. */
export const AlignField = ({ cellKeys }: SelectionProps): ReactElement | null => {
  const { places, align } = Table.useAlign({ cellKeys });
  if (places.length === 0) return null;
  return (
    <Input.Item label="Alignment" padHelpText={false}>
      <Flex.Box x align="center">
        <Select.Buttons<location.XY["x"]>
          value={MultiEdit.common(places.map(({ x }) => x))}
          onChange={(x: location.XY["x"]) => align({ x })}
        >
          {ALIGN_X.map(({ key, name, Icon }) => (
            <Select.Item key={key} itemKey={key} tooltip={name} aria-label={name}>
              <Icon />
            </Select.Item>
          ))}
        </Select.Buttons>
        <Divider.Divider y />
        <Select.Buttons<location.XY["y"]>
          value={MultiEdit.common(places.map(({ y }) => y))}
          onChange={(y: location.XY["y"]) => align({ y })}
        >
          {ALIGN_Y.map(({ key, name, Icon }) => (
            <Select.Item key={key} itemKey={key} tooltip={name} aria-label={name}>
              <Icon />
            </Select.Item>
          ))}
        </Select.Buttons>
      </Flex.Box>
    </Input.Item>
  );
};

interface Side {
  group: Table.Borders.Group;
  name: string;
  Icon: Icon.FC;
  /** Tells what to select when the selection has no such edge. */
  hint?: string;
}

const SIDES: Side[][] = [
  [
    { group: "outside", name: "Outside", Icon: Icon.Border.Outside },
    {
      group: "between_rows",
      name: "Between rows",
      Icon: Icon.Border.BetweenRows,
      hint: "Select two or more rows",
    },
    {
      group: "between_columns",
      name: "Between columns",
      Icon: Icon.Border.BetweenColumns,
      hint: "Select two or more columns",
    },
  ],
  [
    { group: "top", name: "Top", Icon: Icon.Border.Top },
    { group: "bottom", name: "Bottom", Icon: Icon.Border.Bottom },
    { group: "left", name: "Left", Icon: Icon.Border.Left },
    { group: "right", name: "Right", Icon: Icon.Border.Right },
  ],
];

const DEFAULT_LINE = table.lineZ.parse({});
const NO_LINE: table.Line = { ...DEFAULT_LINE, style: "none" };
const WIDTH_BOUNDS = { lower: 1, upper: 8 };

/** Edits the lines on the edges of the cells. */
export const BordersSection = ({ cellKeys }: SelectionProps): ReactElement => {
  const rows = Table.useFormats();
  const merges = Table.Merge.use();
  const dispatch = Table.useSingleDispatch();
  const theme = Theming.use();
  // The fields hold the line to draw next while the cells have none.
  const [next, setNext] = useState(DEFAULT_LINE);
  const { has, none, lines } = Table.Borders.summarize(rows, merges, cellKeys);
  const shown = lines.length > 0 ? lines.map(({ line }) => line) : [next];
  // A new side takes the line that the cells already have.
  const [line] = shown;
  const set = (group: Table.Borders.Group, line?: table.Line): void =>
    dispatch(Table.Borders.set(rows, merges, cellKeys, group, line));
  const change = (change: Partial<table.Line>): void => {
    setNext({ ...line, ...change });
    if (lines.length > 0)
      dispatch(Table.Borders.restyle(rows, merges, cellKeys, change));
  };
  return (
    <Form.Section title="Borders">
      <Input.Item label="Sides" padHelpText={false}>
        <Flex.Box x align="center">
          <Button.Toggle
            value={none}
            tooltip="None"
            aria-label="Border none"
            onChange={() => set("all", none ? undefined : NO_LINE)}
          >
            <Icon.Border.None />
          </Button.Toggle>
          {SIDES.map((sides) => (
            <Fragment key={sides[0].group}>
              <Divider.Divider y />
              {sides.map(({ group, name, Icon, hint }) => {
                const on = has(group);
                return (
                  <Button.Toggle
                    key={group}
                    value={on === true}
                    disabled={on == null}
                    tooltip={on == null ? hint : name}
                    aria-label={`Border ${name.toLowerCase()}`}
                    onChange={() => set(group, on === true ? undefined : line)}
                  >
                    <Icon />
                  </Button.Toggle>
                );
              })}
            </Fragment>
          ))}
        </Flex.Box>
      </Input.Item>
      <Input.Item label="Type" padHelpText={false}>
        <Select.Buttons<table.LineStyle>
          value={MultiEdit.common(shown.map(({ style }) => style))}
          onChange={(style: table.LineStyle) => change({ style })}
        >
          <Select.Item itemKey="solid">Solid</Select.Item>
          <Select.Item itemKey="dashed">Dashed</Select.Item>
          <Select.Item itemKey="dotted">Dotted</Select.Item>
        </Select.Buttons>
      </Input.Item>
      <Input.Item label="Width" padHelpText={false}>
        <Input.Numeric
          aria-label="Border width"
          value={MultiEdit.common(shown.map(({ width }) => width))}
          placeholder="Mixed"
          onChange={(width) => change({ width })}
          endContent="px"
          integer
          bounds={WIDTH_BOUNDS}
        />
      </Input.Item>
      <MultiEdit.ColorField
        label="Color"
        values={shown.map(({ color }) => ({
          value: color,
          fallback: theme.colors.gray.l8,
        }))}
        onChange={(color) => change({ color })}
      />
    </Form.Section>
  );
};

/** Edits the settings of the whole table, for when no cell is selected. */
export const TableForm = (): ReactElement => {
  const gridlines = Table.useGridlines();
  const { count, most, freeze } = Table.useFreeze();
  const dispatch = Table.useSingleDispatch();
  return (
    <Form.Sections x>
      <Form.Section title="Table">
        <Input.Item label="Gridlines" padHelpText={false}>
          <Select.Buttons<table.Gridlines>
            value={gridlines}
            onChange={(value: table.Gridlines) => dispatch(Table.setGridlines(value))}
          >
            <Select.Item itemKey="always">Always</Select.Item>
            <Select.Item itemKey="editing">While editing</Select.Item>
            <Select.Item itemKey="never">Never</Select.Item>
          </Select.Buttons>
        </Input.Item>
        <Input.Item label="Frozen rows" padHelpText={false}>
          <Input.Numeric
            aria-label="Frozen rows"
            value={count.y}
            onChange={(value) => freeze("y", value)}
            integer
            bounds={{ lower: 0, upper: most.y }}
          />
        </Input.Item>
        <Input.Item label="Frozen columns" padHelpText={false}>
          <Input.Numeric
            aria-label="Frozen columns"
            value={count.x}
            onChange={(value) => freeze("x", value)}
            integer
            bounds={{ lower: 0, upper: most.x }}
          />
        </Input.Item>
      </Form.Section>
      <Text.Text status="disabled" center grow>
        No cell selected. Select a cell to view its properties.
      </Text.Text>
    </Form.Sections>
  );
};

// The paths of the colors that a cell holds beside its config.
const FILL = "cell.fillColor";
const LINE = "cell.borders";

/** @returns the colors of the fills and the lines of the cells. */
export const colorRefs = (
  rows: Table.RowFormat[],
  merges: Table.Merge.Merges,
  cellKeys: string[],
): MultiEdit.ColorRef[] => {
  const keys = new Set(Table.Merge.shownOf(merges, cellKeys));
  const fills = rows
    .flatMap(({ cells }) => cells)
    .flatMap(({ key, fillColor }) =>
      fillColor == null || !keys.has(key)
        ? []
        : [{ key, path: FILL, value: fillColor }],
    );
  const lines = Table.Borders.summarize(rows, merges, cellKeys).lines.flatMap(
    ({ edge, line }) =>
      line.color == null ? [] : [{ key: edge, path: LINE, value: line.color }],
  );
  return [...fills, ...lines];
};

/** @returns the actions that change colors from {@link colorRefs}. Skips the others. */
export const setColors = (
  rows: Table.RowFormat[],
  merges: Table.Merge.Merges,
  cellKeys: string[],
  refs: MultiEdit.ColorRef[],
  value: color.Ref,
): table.Action[] => {
  const keysAt = (path: string): string[] =>
    refs.filter((r) => r.path === path).map(({ key }) => key);
  return [
    ...Table.setFillColor(rows, keysAt(FILL), value),
    ...Table.Borders.restyle(
      rows,
      merges,
      cellKeys,
      { color: value },
      new Set(keysAt(LINE)),
    ),
  ];
};
