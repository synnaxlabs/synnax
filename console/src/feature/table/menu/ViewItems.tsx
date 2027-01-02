// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { ReactElement } from "react";

import { CONTROLLED_TOOLTIP, useView } from "@/feature/table/view";

/** The items for how this window shows the table: edit mode, indicators, and place. */
export const ViewItems = (): ReactElement => {
  const view = useView();
  return (
    <>
      {view.canEdit && (
        <Menu.Item
          itemKey="toggleEdit"
          onClick={view.toggleEditing}
          disabled={view.isAcquired}
          aria-description={view.isAcquired ? CONTROLLED_TOOLTIP : undefined}
          tooltip={view.isAcquired ? CONTROLLED_TOOLTIP : undefined}
          tooltipLocation="right"
        >
          {view.editing ? <Icon.EditOff /> : <Icon.Edit />}
          {view.editing ? "Disable editing" : "Enable editing"}
        </Menu.Item>
      )}
      {/* Edit mode always shows the indicators. */}
      {!view.editing && (
        <Menu.Item itemKey="toggleIndicators" onClick={view.toggleIndicators}>
          {view.indicatorsVisible ? <Icon.Hidden /> : <Icon.Visible />}
          {view.indicatorsVisible ? "Hide indicators" : "Show indicators"}
        </Menu.Item>
      )}
      <Menu.Item itemKey="toggleCentered" onClick={view.toggleCentered}>
        {view.centered ? <Icon.Align.BoxTopLeft /> : <Icon.Align.BoxCenter />}
        {view.centered ? "Align table to top left" : "Center table"}
      </Menu.Item>
    </>
  );
};
