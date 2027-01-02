// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, imex, schematic } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Group } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import type { MouseEvent, ReactElement } from "react";

import { Symbol } from "@/feature/schematic/symbol";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Export } from "@/platform/export";
import { Modals } from "@/platform/modals";

interface CreateGroupOptions {
  /** Offers an import of a group from a file in place of a name. */
  offerImport?: boolean;
}

/** useCreateGroup asks for a name and creates a custom symbol group with it. */
export const useCreateGroup = (): ((
  options?: CreateGroupOptions,
) => Promise<group.Key | undefined>) => {
  const { updateAsync } = Group.useCreate();
  const rename = Modals.useRename();
  const importGroup = Symbol.useImportGroup();
  return async ({ offerImport = false } = {}) => {
    const name = await rename({
      initialValue: "",
      allowEmpty: false,
      title: "Schematic.Symbol.Folder.Create",
      icon: <Icon.Group />,
      action: "Create",
      alternative: offerImport
        ? {
            label: "Import folder",
            icon: <Icon.Import />,
            onClick: () => importGroup(),
          }
        : undefined,
    });
    if (name == null || name.length === 0) return undefined;
    const key = uuid.create();
    const created = await updateAsync({
      key,
      name,
      scope: schematic.symbol.TYPE_RESOURCE_ID.type,
    });
    return created ? key : undefined;
  };
};

export interface GroupItemProps {
  itemKey: string;
  name: string;
  icon: ReactElement;
  count: number;
}

/** One group of symbols, with how many it holds. */
export const GroupItem = ({
  itemKey,
  name,
  icon,
  count,
}: GroupItemProps): ReactElement => (
  <Menu.Item
    itemKey={itemKey}
    size="small"
    gap="small"
    textValue={name}
    className={CSS.BE("schematic", "symbols", "groups-item")}
  >
    {icon}
    <Text.Text
      level="small"
      overflow="fade"
      className={CSS.BE("schematic", "symbols", "groups-name")}
    >
      {name}
    </Text.Text>
    <Text.Text
      level="small"
      color={7}
      className={CSS.BE("schematic", "symbols", "count")}
    >
      {count}
    </Text.Text>
  </Menu.Item>
);

// A click inside an active rename would bubble to the item and select the group.
const stopClicksWhileEditing = (e: MouseEvent<HTMLElement>): void => {
  if (e.target instanceof HTMLElement && e.target.isContentEditable)
    e.stopPropagation();
};

export interface CustomGroupItemProps {
  item: group.Group;
}

/** One group of custom symbols, with a name that its menu can edit in place. */
export const CustomGroupItem = ({ item }: CustomGroupItemProps): ReactElement => {
  const { update: rename } = Group.useRename();
  const canRename = Access.useUpdateGranted(group.resourceID(item.key));
  const handleRename = (name: string) => rename({ key: item.key, name });
  return (
    <Menu.Item
      itemKey={item.key}
      size="small"
      gap="small"
      textValue={item.name}
      className={CSS.cls(
        CSS.BE("schematic", "symbols", "groups-item"),
        Menu.CONTEXT_TARGET,
      )}
      data-menu-key={item.key}
      onClickCapture={stopClicksWhileEditing}
    >
      <Icon.Group />
      <Text.MaybeEditable
        id={List.itemNameID(item.key)}
        level="small"
        value={item.name}
        allowDoubleClick={false}
        overflow="fade"
        onChange={canRename ? handleRename : undefined}
        className={CSS.BE("schematic", "symbols", "groups-name")}
      />
    </Menu.Item>
  );
};

export interface GroupContextMenuProps extends Menu.ContextMenuMenuProps {
  groups: group.Group[];
}

export const GroupContextMenu = ({
  keys,
  groups,
}: GroupContextMenuProps): ReactElement | null => {
  const firstKey = keys[0];
  const item = groups.find(({ key }) => key === firstKey);
  const canRename = Access.useUpdateGranted(group.resourceID(firstKey));
  const canDelete = Access.useDeleteGranted(group.resourceID(firstKey));
  const exportGroup = Export.use();
  const deleteSymbolGroup = Symbol.useDeleteGroup();
  if (item == null) return null;
  return (
    <ContextMenu.Menu>
      {canRename && (
        <ContextMenu.RenameItem onClick={() => Text.edit(List.itemNameID(item.key))} />
      )}
      <Menu.Divider />
      <Export.ContextMenuItem
        onClick={() =>
          exportGroup({
            source: async (client) => ({
              stream: await client.schematics.symbols.exportGroup(
                item.key,
                imex.JSON_OPTIONS,
              ),
            }),
            name: item.name,
            extension: "zip",
          })
        }
      />
      <Menu.Divider />
      {canDelete && <ContextMenu.DeleteItem onClick={() => deleteSymbolGroup(item)} />}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};
