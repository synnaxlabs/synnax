// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Table } from "@synnaxlabs/pluto";
import { deep, strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Modals } from "@/platform/modals";

/** What the cell at a position loses in a change to another type. */
interface Loss {
  x: number;
  y: number;
  lost: string[];
}

interface ConfirmChangeParams {
  losses: Loss[];
}

// Cells that lose the same content share a line, so a whole column stays short.
const linesOf = (losses: Loss[]): string[] =>
  [...Map.groupBy(losses, ({ lost }) => strings.naturalLanguageJoin(lost))].map(
    ([lost, cells]) => {
      if (cells.length > 1) return `${cells.length} cells lose their ${lost}.`;
      const [{ x, y }] = cells;
      return `Cell ${Table.getCellColumn(x)}${y + 1} loses its ${lost}.`;
    },
  );

const ConfirmChange = ({
  close,
  losses,
}: Modals.ContentProps<ConfirmChangeParams, boolean>): ReactElement => (
  <Modals.ConfirmLayout
    title="Table.Cell.Change"
    icon={<Icon.Table />}
    message="Change the cell type?"
    description="The change removes the content that the new type lacks."
    confirm={{ label: "Change", variant: "warning" }}
    onConfirm={() => close(true)}
    onCancel={() => close(false)}
  >
    <Flex.Box y gap="tiny">
      {linesOf(losses).map((line) => (
        <Text.Text key={line} level="small" color={9}>
          {line}
        </Text.Text>
      ))}
    </Flex.Box>
  </Modals.ConfirmLayout>
);

const useConfirm = Modals.createPrompt<boolean, ConfirmChangeParams>(ConfirmChange);

const lossesIn = (
  { rows }: table.Table,
  cellKeys: string[],
  variant: Table.Cell.Variant,
): Loss[] =>
  rows.flatMap(({ cells }, y) =>
    cells.flatMap(({ key, config }, x) => {
      if (!cellKeys.includes(key)) return [];
      const lost = Table.Cell.lossesOf(config, variant);
      return lost.length === 0 ? [] : [{ x, y, lost }];
    }),
  );

// A column that is too narrow for the new type widens.
const changeActions = (
  { rows, columns }: table.Table,
  cellKeys: string[],
  variant: Table.Cell.Variant,
): table.Action[] => {
  const minWidth = Table.Cell.REGISTRY[variant].minWidth ?? 0;
  return columns.flatMap((column, x) => {
    const cells = rows.flatMap(({ cells }) => {
      const { key, config } = cells[x];
      if (config.variant === variant || !cellKeys.includes(key)) return [];
      const next = Table.Cell.changeConfig(config, variant);
      return [table.setCell({ cell: { key, config: next } })];
    });
    if (cells.length === 0 || column.size >= minWidth) return cells;
    return [table.resizeCol({ key: column.key, size: minWidth }), ...cells];
  });
};

/**
 * @returns a function that changes cells to a type. It asks first when a cell loses
 * content, asks again if what the cells lose changes while it asks, and resolves false
 * when the user keeps the old type.
 */
export const useChangeVariant = (): ((
  cellKeys: string[],
  variant: Table.Cell.Variant,
) => Promise<boolean>) => {
  const getCurrent = Table.useGetCurrent({ key: Table.useKey() });
  const dispatch = Table.useSingleDispatch();
  const confirm = useConfirm();
  return async (cellKeys, variant) => {
    let current = getCurrent();
    if (current == null) return false;
    let losses = lossesIn(current, cellKeys, variant);
    while (losses.length > 0) {
      if ((await confirm({ losses })) !== true) return false;
      current = getCurrent();
      if (current == null) return false;
      const now = lossesIn(current, cellKeys, variant);
      if (deep.equal(losses, now)) break;
      losses = now;
    }
    const actions = changeActions(current, cellKeys, variant);
    if (actions.length > 0) dispatch(actions);
    return true;
  };
};
