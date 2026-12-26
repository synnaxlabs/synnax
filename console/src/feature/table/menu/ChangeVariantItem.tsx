// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Table } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Session } from "@/session";

/**
 * Change cell type, for a selection in edit mode. It opens the cell types in the
 * toolbar, where a click changes the selection. Renders nothing otherwise.
 */
export const ChangeVariantItem = (): ReactElement | null => {
  const key = Table.useKey();
  const { editable, cells } = Table.Menu.useContext();
  const dispatch = Session.useDispatch();
  if (!editable || cells.length === 0) return null;
  const handleClick = (): void => {
    dispatch(Session.Table.selectToolbarTab({ key, tab: "cells" }));
    dispatch(Session.Nav.showBottom({}));
  };
  return (
    <Menu.Item itemKey="changeCellType" onClick={handleClick}>
      <Icon.Sync />
      Change cell type
    </Menu.Item>
  );
};
