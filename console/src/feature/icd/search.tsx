// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { ICD } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  ContextMenu as ICDContextMenu,
  type MenuItemKey,
} from "@/feature/icd/ContextMenu";
import { Handle } from "@/platform/handle";
import { Palette } from "@/platform/palette";
import { Panel } from "@/platform/panel";
import { Search } from "@/platform/search";

const ICON = <Icon.Library />;

const useActions = (item: resource.Resource): Palette.Action[] => {
  const open = Panel.useOpenResource();
  const [enter, beside] = Search.useOpenActions(item, open);
  const rename = Search.useRenameAction(item, ICD.useRename(), "ICD", String);
  return [enter, beside, rename].filter((a) => a != null);
};

const Pane = ({ item }: Search.PartProps): ReactElement => {
  const { data } = ICD.useResult({ key: item.id.key });
  const actions = useActions(item);
  return (
    <>
      <Search.Detail icon={ICON} title={item.name} aside="ICD">
        <Handle.Path path={data?.handle} />
      </Search.Detail>
      <Palette.ActionBar actions={actions} />
    </>
  );
};

const REPLACED_ITEMS: MenuItemKey[] = ["open"];

const ContextMenu = ({ item }: Search.PartProps): ReactElement => {
  const actions = useActions(item);
  return (
    <ICDContextMenu
      keys={[item.id.key]}
      primaryMenuItems={<Palette.ActionItems actions={actions} />}
      replacedItems={REPLACED_ITEMS}
    />
  );
};

const ListItem = Search.createListItem({ icon: ICON, Pane, ContextMenu });

export const SEARCH_LIST_ITEMS: Search.ListItems = { icd: ListItem };
