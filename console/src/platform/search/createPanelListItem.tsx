// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import type { Icon } from "@synnaxlabs/lyra/icon";
import type { FC, ReactElement, ReactNode } from "react";

import { Palette } from "@/platform/palette";
import { Panel } from "@/platform/panel";
import {
  createListItem,
  type ListItem,
  type PartProps,
  type Rename,
  useOpenActions,
  useRenameAction,
} from "@/platform/search/ListItem";
import { Detail } from "@/platform/search/Pane";

export interface CreatePanelListItemParams {
  icon: Icon.ReactElement;
  /** Names the type in the pane and in the rename modal, such as "Line plot". */
  typeName: string;
  useRename: () => Rename<string>;
  /** Shows what sets one resource of the type apart from another. */
  Fields: FC<{ resourceKey: string }>;
  /** The context menu of the type. The palette actions go first in it. */
  ContextMenu: FC<{ keys: string[]; primaryMenuItems: ReactNode }>;
}

/**
 * Creates the result of a type that opens in a panel. Its actions open the resource,
 * open it beside the focused tab, and rename it.
 */
export const createPanelListItem = ({
  icon,
  typeName,
  useRename,
  Fields,
  ContextMenu: Menu,
}: CreatePanelListItemParams): ListItem => {
  const useActions = (item: resource.Resource): Palette.Action[] => {
    const open = Panel.useOpenResource();
    const [enter, beside] = useOpenActions(item, open);
    const rename = useRenameAction(item, useRename(), typeName, String);
    return [enter, beside, rename].filter((a) => a != null);
  };
  const Pane = ({ item }: PartProps): ReactElement => {
    const actions = useActions(item);
    return (
      <>
        <Detail icon={icon} title={item.name} aside={typeName}>
          <Fields resourceKey={item.id.key} />
        </Detail>
        <Palette.ActionBar actions={actions} />
      </>
    );
  };
  const ContextMenu = ({ item }: PartProps): ReactElement => {
    const actions = useActions(item);
    return (
      <Menu
        keys={[item.id.key]}
        primaryMenuItems={<Palette.ActionItems actions={actions} />}
      />
    );
  };
  return createListItem({ icon, Pane, ContextMenu });
};
