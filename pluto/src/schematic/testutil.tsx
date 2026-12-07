// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu } from "@synnaxlabs/lyra/menu";
import type { ReactElement } from "react";

import { Menu as SchematicMenu } from "@/schematic/menu";

/** The menu parts that Pluto owns, in the order of the Console's schematic menu. */
export const PartsMenu = (): ReactElement => (
  <>
    <SchematicMenu.ClipboardItems />
    <SchematicMenu.SelectAllItem />
    <Menu.Divider />
    <SchematicMenu.GroupItems />
    <SchematicMenu.LockItems />
    <SchematicMenu.LineItems />
    <SchematicMenu.SelectConnectedItem />
    <SchematicMenu.SelectSameKindItem />
    <SchematicMenu.ZoomItems />
    <Menu.Divider />
    <SchematicMenu.HistoryItems />
    <Menu.Divider />
    <SchematicMenu.DeleteItem />
  </>
);
