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
import { List as Base } from "@synnaxlabs/lyra/list";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Resource } from "@synnaxlabs/pluto";
import { record } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Palette } from "@/platform/palette";
import type { Search } from "@/platform/search";

const emptyContent = (
  <Text.Text status="disabled" center level="h4">
    <Icon.Resources />
    No resources found
  </Text.Text>
);

export interface ListProps extends Palette.ListProps<resource.Resource> {
  items: Search.ListItems;
}

export interface ListItemProps
  extends Base.ItemProps<string>, Pick<ListProps, "items"> {}

export const ListItem = ({ items, ...props }: ListItemProps): ReactElement | null => {
  const item = Base.useItem<string, resource.Resource>(props.itemKey);
  if (item == null) return null;
  const Item = items[item.id.type];
  if (Item == null) return null;
  return <Item {...props} />;
};

export interface PartProps extends Pick<ListProps, "items"> {
  itemKey: string;
  part: "Pane" | "ContextMenu";
}

export const Part = ({ items, itemKey, part }: PartProps): ReactElement | null => {
  const item = Base.useItem<string, resource.Resource>(itemKey);
  if (item == null) return null;
  const Component = items[item.id.type]?.[part];
  if (Component == null) return null;
  return <Component item={item} />;
};

const PAGE_SIZE = 20;

export const List = ({ items, ...rest }: ListProps): ReactElement => {
  const listItem = ({ key, ...props }: Base.ItemProps<string>) => (
    <ListItem key={key} {...props} items={items} />
  );
  const pane = ({ itemKey }: Palette.PaneProps) => (
    <Part items={items} itemKey={itemKey} part="Pane" />
  );
  const menu: Menu.ContextMenuProps["menu"] = ({ keys }) =>
    keys.length === 1 ? (
      <Part key={keys[0]} items={items} itemKey={keys[0]} part="ContextMenu" />
    ) : null;
  const listProps = Resource.useList({
    query: { types: record.keys(items) },
    pageSize: PAGE_SIZE,
  });
  return (
    <Palette.BaseList
      emptyContent={listProps.answered && emptyContent}
      listItem={listItem}
      pane={pane}
      menu={menu}
      {...listProps}
      {...rest}
    />
  );
};
List.displayName = "Search.List";
