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

import { Control } from "@/telem/control";
import { useContext } from "@/vis/diagram/Context";
import { CONTROLLED_TOOLTIP } from "@/vis/diagram/controlled";

export interface ToggleEditItemProps extends Omit<
  Menu.ItemProps,
  "itemKey" | "onClick" | "children"
> {}

export const ToggleEditItem = ({
  disabled,
  ...rest
}: ToggleEditItemProps): ReactElement => {
  const { editable, onEditableChange } = useContext();
  const { status } = Control.useContext();
  const controlled = status === "acquired";
  return (
    <Menu.Item
      itemKey="toggle-edit"
      onClick={() => onEditableChange(!editable)}
      disabled={disabled || controlled}
      aria-description={controlled ? CONTROLLED_TOOLTIP : undefined}
      tooltip={controlled ? CONTROLLED_TOOLTIP : undefined}
      tooltipLocation="right"
      {...rest}
    >
      {editable ? <Icon.EditOff /> : <Icon.Edit />}
      {editable ? "Disable editing" : "Enable editing"}
    </Menu.Item>
  );
};
