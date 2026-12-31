// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu } from "@synnaxlabs/lyra/menu";
import { Diagram, Schematic } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { ArrangeItems } from "@/feature/schematic/menu/ArrangeItems";
import { OpenLinePlotItem } from "@/feature/schematic/menu/OpenLinePlotItem";
import { PropertiesItems } from "@/feature/schematic/menu/PropertiesItems";
import { SymbolMenuItems } from "@/feature/schematic/toolbar/selection";
import { Framer } from "@/platform/framer";
import { Session } from "@/session";

/**
 * The context menu of a schematic canvas. Each part shows only the items for what the
 * menu acts on, and the menu hides a divider with no items on one side.
 */
export const CanvasMenu = (): ReactElement => {
  const { canEdit } = Session.Schematic.useSelectEditable();
  const canCommand = Framer.useCanCommand();
  return (
    <>
      <OpenLinePlotItem />
      <Menu.Divider />
      <Schematic.Menu.ClipboardItems />
      <PropertiesItems />
      <Schematic.Menu.SelectAllItem />
      <Menu.Divider />
      <ArrangeItems />
      <Schematic.Menu.GroupItems />
      <Schematic.Menu.ContainerItems />
      <Schematic.Menu.LockItems />
      <SymbolMenuItems />
      <Schematic.Menu.UnitsItem />
      <Schematic.Menu.LineItems />
      <Schematic.Menu.SelectConnectedItem />
      <Schematic.Menu.SelectSameKindItem />
      <Schematic.Menu.ZoomItems />
      <Menu.Divider />
      <Schematic.Menu.HistoryItems />
      <Menu.Divider />
      <Schematic.Menu.DeleteItem />
      <Menu.Divider />
      {canEdit && <Diagram.Menu.ToggleEditItem />}
      {canCommand && <Schematic.Menu.ControlItems />}
    </>
  );
};
