// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/MoveToFolder.css";

import { type channel, group, type project } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Flux, Group, Project, Synnax } from "@synnaxlabs/pluto";
import { type ReactElement, useSyncExternalStore } from "react";

import { BY_NAME, FOLDERS } from "@/platform/channel/folders";
import { useCreateFolder } from "@/platform/channel/useCreateFolder";
import { useMoveToFolder } from "@/platform/channel/useMoveToFolder";
import { CSS } from "@/platform/css";

const NONE = "none";

const GLOBAL = "global";

// A move ends the task, so a pick closes the whole menu.
const CLOSES = { propagateClick: true, [Menu.CLOSES_ATTRIBUTE]: true };

/** @returns the project that holds the folder, "global", or null while it loads. */
const useHolder = (folder: group.Group): project.Key | typeof GLOBAL | null => {
  const client = Synnax.use();
  const subscribe = (onChange: () => void) =>
    client?.groups.onAncestorsChange(folder.key, onChange) ?? (() => {});
  return useSyncExternalStore(subscribe, () => {
    const ancestors = client?.groups.getCachedAncestors(folder.key);
    if (ancestors == null) return null;
    const { parent } = ancestors.at(-1) ?? folder;
    return parent?.type === "project" ? parent.key : GLOBAL;
  });
};

interface HolderProps {
  folder: group.Group;
  home?: project.Key;
}

/** Names the project of a folder when a move there changes the project. */
const Holder = ({ folder, home }: HolderProps): ReactElement | null => {
  const holder = useHolder(folder);
  const stays = holder == null || holder === (home ?? GLOBAL);
  const { data } = Project.useResult(
    stays || holder === GLOBAL ? null : { key: holder },
  );
  const name = holder === GLOBAL ? "Global" : data?.name;
  if (stays || name == null) return null;
  return (
    <Text.Text level="small" color={9} className={CSS.BE("move-to-folder", "holder")}>
      {name}
    </Text.Text>
  );
};

interface ItemProps
  extends List.ItemRenderProps<group.Key>, Pick<HolderProps, "home"> {}

const Item = ({ home, ...props }: ItemProps): ReactElement | null => {
  const folder = List.useItem<group.Key, group.Group>(props.itemKey);
  if (folder == null) return null;
  return (
    <Group.ListItem
      {...props}
      {...CLOSES}
      endContent={<Holder folder={folder} home={home} />}
    />
  );
};

export interface MoveToFolderProps {
  channels: readonly channel.Channel[];
}

/**
 * A submenu that moves the channels to a folder, or out of every folder. A folder that
 * it creates sits at the top of the project that holds the channels.
 */
export const MoveToFolder = ({ channels }: MoveToFolderProps): ReactElement => {
  const [first] = channels;
  const shared = channels.every((ch) => ch.group === first.group);
  const current = shared ? (first.group ?? undefined) : undefined;
  const home = channels.every((ch) => ch.project === first.project)
    ? first.project
    : undefined;
  const canCreate = Access.useCreateGranted(group.TYPE_RESOURCE_ID);
  const move = useMoveToFolder();
  const create = useCreateFolder({
    project: home,
    onCreate: (key) => move(channels, key),
  });
  const { data, getItem, subscribe, status, more, search } = Flux.useList(
    (client) => client.groups,
    {
      name: "folders",
      query: {
        // The current folder leads the list.
        where:
          current == null ? FOLDERS : { ...FOLDERS, not: { key: { in: [current] } } },
        order: BY_NAME,
      },
    },
  );
  // Reads the folders above each listed folder, which name it.
  Group.useResultAncestors({ keys: current == null ? data : [current, ...data] });
  const handleChange = (next: group.Key | null): void => {
    if (next != null) move(channels, next === NONE ? undefined : next);
  };
  return (
    <Menu.Sub itemKey="moveToFolder" textValue="Move to folder">
      <Menu.SubTrigger>
        <Icon.Group />
        Move to folder
      </Menu.SubTrigger>
      <Select.Frame<group.Key, group.Group | undefined>
        value={shared ? (current ?? NONE) : undefined}
        onChange={handleChange}
        data={data}
        getItem={getItem}
        subscribe={subscribe}
        onFetchMore={more}
        closeDialogOnSelect
      >
        <Select.Dialog
          surface="menu"
          aria-label="Move to folder"
          className={CSS.B("move-to-folder")}
        >
          <Select.Body<group.Key>
            resourceName="folder"
            onSearch={search}
            status={status}
            fixedItems={
              current != null && <Group.ListItem itemKey={current} disabled />
            }
            footer={
              <>
                <Menu.Divider />
                {canCreate && (
                  <Select.CreateItem<group.Key, group.Group>
                    resourceName="folder"
                    modal
                    onCreate={create}
                  />
                )}
                <Select.Item<group.Key>
                  itemKey={NONE}
                  textValue="No folder"
                  disabled={shared && current == null}
                  {...CLOSES}
                >
                  <Icon.None />
                  No folder
                </Select.Item>
              </>
            }
          >
            {({ key, ...rest }) => <Item key={key} {...rest} home={home} />}
          </Select.Body>
        </Select.Dialog>
      </Select.Frame>
    </Menu.Sub>
  );
};
