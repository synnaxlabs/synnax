// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { List } from "@synnaxlabs/lyra/list";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, ICD } from "@synnaxlabs/pluto";
import { type ReactElement, useState } from "react";

import { ContextMenu } from "@/feature/icd/ContextMenu";
import { useCreate } from "@/feature/icd/useCreate";
import { useOpen } from "@/feature/icd/useOpen";
import { Collection } from "@/platform/collection";
import { UsedBy } from "@/platform/used-by";

const COLUMNS: List.Column[] = [
  { name: "Name", width: "minmax(24rem, 1fr)" },
  { name: "Messages", width: "12rem" },
  { name: "Used by", width: "14rem" },
];

const NO_USES: UsedBy.Use[] = [];

/** Every ICD's uses, read in one request that a deleted ICD cannot fail. */
const ALL_USES: ICD.ListQuery = { includeUses: true };

/**
 * Returns the tasks that use the ICD and that the caller can read, or undefined while
 * they load or after their read fails.
 */
const useUses = (key: icd.Key): UsedBy.Use[] | undefined => {
  const { data } = ICD.useResultList(ALL_USES);
  if (data == null) return undefined;
  return data.find((i) => i.key === key)?.uses?.map((id) => ({ id })) ?? NO_USES;
};

const Item = (props: List.ItemProps<icd.Key>): ReactElement | null => {
  const { itemKey } = props;
  const item = List.useItem<icd.Key, icd.ICD>(itemKey);
  const canRename = Access.useUpdateGranted(icd.resourceID(itemKey));
  const { update: rename } = ICD.useRename();
  const itemClass = Collection.useItemClass(itemKey);
  const open = useOpen();
  const [element, setElement] = useState<HTMLElement | null>(null);
  const uses = useUses(itemKey);
  if (item == null) return null;
  return (
    <Select.Item<icd.Key>
      {...props}
      ref={setElement}
      checkable
      align="center"
      aria-label={item.name}
      onActivate={() => open(itemKey)}
      className={itemClass}
    >
      <List.Cells>
        <List.Cell>
          <Text.MaybeEditable
            id={List.itemNameID(itemKey)}
            value={item.name}
            onChange={canRename && ((name) => rename({ key: itemKey, name }))}
            allowDoubleClick={false}
            overflow="fade"
          />
        </List.Cell>
        <List.Cell>
          <Text.Text level="small" color={9}>
            {item.messages.length}
          </Text.Text>
        </List.Cell>
        <List.Cell>
          <UsedBy.Popover itemKey={itemKey} kind="ICD" uses={uses} anchor={element} />
        </List.Cell>
      </List.Cells>
    </Select.Item>
  );
};

const handleRename = ({ key }: icd.ICD) => Text.edit(List.itemNameID(key));

const ICDsMenu = ({ keys }: Menu.ContextMenuMenuProps): ReactElement => (
  <ContextMenu keys={keys} onRename={handleRename} />
);

const menu = Component.renderProp(ICDsMenu);

/**
 * Every ICD, with its message count and the tasks that use it. A click opens the ICD in
 * a tab, and the menu of the selected ICDs renames, imports into, or deletes them.
 */
export const Settings = (): ReactElement => {
  const list = ICD.useList({ pageSize: 1000 });
  const canCreate = Access.useCreateGranted(icd.TYPE_RESOURCE_ID);
  const create = useCreate();
  return (
    <Collection.Table<icd.Key, icd.ICD>
      list={list}
      columns={COLUMNS}
      noun="ICDs"
      menu={menu}
      createLabel={canCreate ? "Create ICD" : undefined}
      onCreate={create}
    >
      {({ key, ...p }) => <Item key={key} {...p} />}
    </Collection.Table>
  );
};
