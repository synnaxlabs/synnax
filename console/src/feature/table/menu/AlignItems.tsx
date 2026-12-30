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

import { ALIGN_X } from "@/feature/table/align";

/**
 * The Align submenu in edit mode, for the selected cells whose content has a side.
 * Renders nothing when only controls are selected.
 */
export const AlignItems = (): ReactElement | null => {
  const { editable, cells } = Table.Menu.useContext();
  const cellKeys = Table.Merge.useShown({ cellKeys: cells });
  const { places, align } = Table.useAlign({ cellKeys });
  if (!editable || places.length === 0) return null;
  return (
    <Menu.Sub itemKey="align" textValue="Align">
      <Menu.SubTrigger>
        <Icon.TextAlign.Center />
        Align
      </Menu.SubTrigger>
      <Menu.Dialog aria-label="Align">
        <Menu.Menu gap="small">
          {ALIGN_X.map(({ key, name, Icon }) => (
            <Menu.Item key={key} itemKey={key} onClick={() => align({ x: key })}>
              <Icon />
              {name}
            </Menu.Item>
          ))}
        </Menu.Menu>
      </Menu.Dialog>
    </Menu.Sub>
  );
};
