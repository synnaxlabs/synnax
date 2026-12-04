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
import type { ReactElement } from "react";

import { useContext } from "@/vis/diagram/Context";
import { ZOOM_TRIGGERS } from "@/vis/diagram/triggers";
import type { View } from "@/vis/diagram/view";

interface Entry {
  icon: ReactElement;
  label: string;
}

const ENTRIES: Record<View.ZoomCommand, Entry> = {
  in: { icon: <Icon.Add />, label: "Zoom in" },
  out: { icon: <Icon.Subtract />, label: "Zoom out" },
  fit: { icon: <Icon.Expand />, label: "Zoom to fit" },
  selection: { icon: <Icon.Selection />, label: "Zoom to selection" },
  actual: { icon: <Icon.Zoom />, label: "Zoom to 100%" },
};

export interface ZoomItemProps extends Omit<
  Menu.ItemProps,
  "itemKey" | "onClick" | "children"
> {
  command: View.ZoomCommand;
}

/** A menu item that zooms the diagram, with the key of its command. */
export const ZoomItem = ({ command, ...rest }: ZoomItemProps): ReactElement => {
  const { zoom } = useContext();
  const { icon, label } = ENTRIES[command];
  return (
    <Menu.Item
      itemKey={`zoom-${command}`}
      onClick={() => zoom(command)}
      triggerIndicator={ZOOM_TRIGGERS[command][0]}
      {...rest}
    >
      {icon}
      {label}
    </Menu.Item>
  );
};
