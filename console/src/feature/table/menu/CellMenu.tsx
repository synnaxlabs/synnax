// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu } from "@synnaxlabs/lyra/menu";
import { Table } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { AlignItems } from "@/feature/table/menu/AlignItems";
import { ArrangeItems } from "@/feature/table/menu/ArrangeItems";
import { ChangeVariantItem } from "@/feature/table/menu/ChangeVariantItem";
import { MergeItems } from "@/feature/table/menu/MergeItems";
import { OpenLinePlotItem } from "@/feature/table/menu/OpenLinePlotItem";
import { PropertiesItems } from "@/feature/table/menu/PropertiesItems";
import { ViewItems } from "@/feature/table/menu/ViewItems";
import { ContextMenu } from "@/platform/context-menu";
import { Framer } from "@/platform/framer";

/**
 * The context menu of the cells of a table, in the order of a schematic's. Each part
 * shows only the items for what the menu acts on, and the menu hides a divider with no
 * items on one side.
 */
export const CellMenu = (): ReactElement => {
  const canCommand = Framer.useCanCommand();
  return (
    <>
      <OpenLinePlotItem />
      <Menu.Divider />
      <Table.Menu.ClipboardItems />
      <PropertiesItems />
      <Table.Menu.SelectAllItem />
      <Menu.Divider />
      <Table.Menu.InsertItems />
      <Table.Menu.FreezeItems />
      <Menu.Divider />
      <AlignItems />
      <ArrangeItems />
      <MergeItems />
      <Table.Menu.EditTextItem />
      <ChangeVariantItem />
      <Table.Menu.UnitsItem />
      <Table.Menu.SelectSameTypeItem />
      <Menu.Divider />
      <Table.Menu.HistoryItems />
      <Menu.Divider />
      <Table.Menu.DeleteItems />
      <Menu.Divider />
      <ViewItems />
      {canCommand && <Table.Menu.ControlItems />}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </>
  );
};
