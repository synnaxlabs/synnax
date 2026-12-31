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
import { Access, Flux, Group } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { FolderHolder, type FolderHolderProps } from "@/platform/channel/FolderHolder";
import { BY_NAME, FOLDERS } from "@/platform/channel/folders";
import { useCreateFolder } from "@/platform/channel/useCreateFolder";
import { useMoveToFolder } from "@/platform/channel/useMoveToFolder";
import { CSS } from "@/platform/css";

const NONE = "none";

// A move ends the task, so a pick closes the whole menu.
const CLOSES = { propagateClick: true, [Menu.CLOSES_ATTRIBUTE]: true };

interface ItemProps
  extends List.ItemRenderProps<group.Key>, Pick<FolderHolderProps, "home"> {}

const Item = ({ home, ...props }: ItemProps): ReactElement | null => {
  const folder = List.useItem<group.Key, group.Group>(props.itemKey);
  if (folder == null) return null;
  return (
    <Group.ListItem
      {...props}
      {...CLOSES}
      endContent={<FolderHolder folder={folder} home={home} />}
    />
  );
};

export interface FolderMenuProps {
  /** The folder of the items, null at the top, or undefined when they differ. */
  current?: group.Key | null;
  /** The project of the items. A folder that the menu creates sits at its top. */
  home?: project.Key;
  /** Takes the picked folder, or undefined for none. */
  onMove: (folder?: group.Key) => void;
}

/** A submenu that moves items to a folder of channels, or out of every folder. */
export const FolderMenu = ({
  current: folder,
  home,
  onMove,
}: FolderMenuProps): ReactElement => {
  const current = folder ?? undefined;
  const canCreate = Access.useCreateGranted(group.TYPE_RESOURCE_ID);
  const create = useCreateFolder({ project: home, onCreate: onMove });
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
    if (next != null) onMove(next === NONE ? undefined : next);
  };
  return (
    <Menu.Sub itemKey="moveToFolder" textValue="Move to folder">
      <Menu.SubTrigger>
        <Icon.Group />
        Move to folder
      </Menu.SubTrigger>
      <Select.Frame<group.Key, group.Group | undefined>
        value={folder === null ? NONE : current}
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
                  disabled={folder === null}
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

export interface MoveToFolderProps {
  channels: readonly channel.Channel[];
}

/** A submenu that moves the channels to a folder, or out of every folder. */
export const MoveToFolder = ({ channels }: MoveToFolderProps): ReactElement => {
  const [first] = channels;
  const move = useMoveToFolder();
  return (
    <FolderMenu
      current={
        channels.every((ch) => ch.group === first.group)
          ? (first.group ?? null)
          : undefined
      }
      home={
        channels.every((ch) => ch.project === first.project) ? first.project : undefined
      }
      onMove={(folder) => move(channels, folder)}
    />
  );
};
