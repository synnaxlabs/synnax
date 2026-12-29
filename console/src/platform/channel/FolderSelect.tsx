// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, type project as clientProject } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Access, Group } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  FolderHolder,
  type FolderHolderProps,
  GLOBAL,
  useFolderHolder,
} from "@/platform/channel/FolderHolder";
import { BY_NAME, FOLDERS } from "@/platform/channel/folders";
import { useCreateFolder } from "@/platform/channel/useCreateFolder";

const QUERY: group.RetrieveMultipleParams = { where: FOLDERS, order: BY_NAME };

/** Selects no folder. As the zero key, it names no group for the select to read. */
const NONE = "";

interface HomeItemProps
  extends List.ItemRenderProps<group.Key>, Pick<FolderHolderProps, "home"> {}

const HomeItem = ({ home, ...props }: HomeItemProps): ReactElement | null => {
  const folder = List.useItem<group.Key, group.Group>(props.itemKey);
  return folder == null ? null : (
    <LoadedHomeItem {...props} folder={folder} home={home} />
  );
};

const LoadedHomeItem = ({
  folder,
  home,
  ...props
}: HomeItemProps & { folder: group.Group }): ReactElement => {
  const holder = useFolderHolder(folder);
  return (
    <Group.ListItem
      {...props}
      disabled={holder != null && holder !== GLOBAL && holder !== home}
      endContent={<FolderHolder folder={folder} home={home} />}
    />
  );
};

export interface FolderSelectProps {
  value: group.Key | undefined;
  onChange: (next: group.Key | undefined) => void;
  /** The project that a new folder sits at the top of. Without it, it is global. */
  project?: clientProject.Key;
  /**
   * Names the holder of each folder that is not in the project, and disables a folder
   * of another project. A global folder stays open.
   */
  inProject?: boolean;
  triggerProps?: Group.SelectSingleProps["triggerProps"];
  /** What the trigger shows for no folder. Defaults to "No folder". */
  noneLabel?: string;
}

/** Selects the folder of a channel. */
export const FolderSelect = ({
  value,
  onChange,
  project,
  inProject = false,
  triggerProps,
  noneLabel,
}: FolderSelectProps): ReactElement => {
  const canCreate = Access.useCreateGranted(group.TYPE_RESOURCE_ID);
  const handleCreate = useCreateFolder({ project, onCreate: onChange });
  return (
    <Group.SelectSingle
      resourceName="folder"
      value={value ?? NONE}
      onChange={(next: group.Key | null) =>
        onChange(next == null || next === NONE ? undefined : next)
      }
      query={QUERY}
      allowNone
      full="x"
      triggerProps={triggerProps}
      {...(inProject && {
        children: ({
          key,
          ...p
        }: List.ItemRenderProps<group.Key> & { key: string }) => (
          <HomeItem key={key} {...p} home={project} />
        ),
      })}
      footer={
        <>
          <Menu.Divider />
          {canCreate && (
            <Select.CreateItem<group.Key, group.Group>
              resourceName="folder"
              onCreate={handleCreate}
            />
          )}
          <Select.Item<group.Key>
            itemKey={NONE}
            textValue="No folder"
            label={noneLabel}
          >
            <Icon.None />
            No folder
          </Select.Item>
        </>
      }
    />
  );
};
