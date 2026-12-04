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
import { List } from "@synnaxlabs/lyra/list";
import { Text } from "@synnaxlabs/lyra/text";
import type { ComponentType, FC } from "react";

import { Palette } from "@/platform/palette";
import { Panel } from "@/platform/panel";

export interface DetailsProps {
  resource: resource.Resource;
}

interface BaseListItemProps extends Omit<Palette.ListItemProps, "onSelect"> {
  icon: Icon.ReactElement;
  onSelect: (item: resource.Resource) => void;
  Details?: ComponentType<DetailsProps>;
}

const BaseListItem = ({ icon, onSelect, Details, ...rest }: BaseListItemProps) => {
  const { itemKey } = rest;
  const item = List.useItem<string, resource.Resource>(itemKey);
  if (item == null) return null;
  const { name } = item;
  return (
    <Palette.ListItem {...rest} justify="start" onSelect={() => onSelect(item)}>
      <Text.Text weight={450} gap="medium" overflow="fade">
        {icon}
        {name}
      </Text.Text>
      {Details != null && <Details resource={item} />}
    </Palette.ListItem>
  );
};

export interface ListItemProps extends Omit<BaseListItemProps, "icon" | "onSelect"> {}

export interface ListItem extends FC<ListItemProps> {}

export interface ListItems extends Partial<Record<resource.Type, ListItem>> {}

export interface CreateListItemParams extends Pick<BaseListItemProps, "icon"> {
  useOnSelect?: () => (item: resource.Resource) => void;
  /** Follows the name, such as a channel's folders, so items of one name differ. */
  Details?: ComponentType<DetailsProps>;
}

export const createListItem = ({
  icon,
  useOnSelect = Panel.useOpenResource,
  Details,
}: CreateListItemParams): ListItem => {
  const Item = (props: ListItemProps) => (
    <BaseListItem icon={icon} onSelect={useOnSelect()} Details={Details} {...props} />
  );
  return Item;
};
