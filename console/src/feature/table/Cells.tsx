// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Component } from "@synnaxlabs/lyra/component";
import { Haul } from "@synnaxlabs/lyra/haul";
import { List } from "@synnaxlabs/lyra/list";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Table } from "@synnaxlabs/pluto";
import { record } from "@synnaxlabs/x";
import type { DragEvent, ReactElement } from "react";

import { useChangeVariant } from "@/feature/table/useChangeVariant";
import { useChanging } from "@/feature/table/useChanging";
import { CSS } from "@/platform/css";
import { Toolbar } from "@/platform/toolbar";
import { Session } from "@/session";

interface Item {
  key: Table.Cell.Variant;
  name: string;
}

const ITEMS: Item[] = record
  .entries(Table.Cell.REGISTRY)
  .map(([key, { name }]) => ({ key, name }));

const HAUL_DRAG_PROPS: Haul.UseDragProps = { type: "Table-Cells", key: "cells" };

const CellItem = (props: List.ItemProps<string>): ReactElement | null => {
  const key = Table.useKey();
  const item = List.useItem<string, Item>(props.itemKey);
  const selected = Session.Table.useSelectSelectedCellKeys();
  const changing = useChanging();
  const cells = Table.useCells({ cellKeys: selected });
  const changeVariant = useChangeVariant();
  const dispatch = Session.useDispatch();
  const handleError = Status.useErrorHandler();
  const { startDrag, onDragEnd } = Haul.useDrag(HAUL_DRAG_PROPS);
  if (item == null) return null;
  const { key: variant, name } = item;
  const preview = <Table.Cell.Preview variant={variant} />;
  const current =
    cells.size > 0 && [...cells.values()].every((c) => c.variant === variant);
  const handleClick = (): void =>
    handleError(async () => {
      const changed = await changeVariant(selected, variant);
      if (changed && changing)
        dispatch(Session.Table.selectToolbarTab({ key, tab: "properties" }));
    }, "Failed to change cell type");
  const handleDragStart = (event: DragEvent<HTMLElement>): void =>
    startDrag({
      event,
      items: [Table.Cell.createHaulItem(variant)],
      preview,
      anchor: "corner",
    });
  return (
    <Toolbar.PaletteItem
      draggable
      selected={changing && current}
      onDragStart={handleDragStart}
      onDragEnd={onDragEnd}
      onClick={handleClick}
      {...props}
    >
      <div className={CSS.BE("table", "cell-preview")}>{preview}</div>
      <Text.Text level="small" lineClamp={2}>
        {name}
      </Text.Text>
    </Toolbar.PaletteItem>
  );
};

const cellItem = Component.renderProp(CellItem);

/**
 * The cell types. A drag changes the cells that it lands on, and a click changes the
 * selected cells.
 */
export const Cells = (): ReactElement => {
  const { data, getItem } = List.useStaticData<string, Item>({ data: ITEMS });
  const changing = useChanging();
  return (
    <Toolbar.Palette y full changing={changing} className={CSS.BE("table", "cells")}>
      <List.Frame<string, Item> data={data} getItem={getItem}>
        <Toolbar.PaletteList>
          <List.Items>{cellItem}</List.Items>
        </Toolbar.PaletteList>
      </List.Frame>
    </Toolbar.Palette>
  );
};
