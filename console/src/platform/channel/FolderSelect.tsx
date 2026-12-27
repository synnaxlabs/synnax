// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, group } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Access, Group } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Group as PlatformGroup } from "@/platform/group";
import { Modals } from "@/platform/modals";
import type { Tree } from "@/platform/tree";

const FOLDER_QUERY: group.RetrieveMultipleParams = {
  where: { scope: { eq: "channel" } },
};

/** Selects no folder. As the zero key, it names no group for the select to read. */
const NONE = "";

export interface FolderSelectProps {
  value: group.Key | undefined;
  onChange: (next: group.Key | undefined) => void;
  /** The tier of a folder that the select creates. */
  tier: Tree.Tier;
  triggerProps?: Group.SelectSingleProps["triggerProps"];
}

/** Selects the folder of a channel. It creates a folder at the top of the tier. */
export const FolderSelect = ({
  value,
  onChange,
  tier,
  triggerProps,
}: FolderSelectProps): ReactElement => {
  const canCreate = Access.useCreateGranted(group.TYPE_RESOURCE_ID);
  const promptName = Modals.useRename();
  const { updateAsync: create } = Group.useCreate();
  const createFolder = async (name: string): Promise<void> => {
    const key = uuid.create();
    const placement = PlatformGroup.placement(
      channel.TYPE_RESOURCE_ID,
      channel.TYPE_RESOURCE_ID,
      tier,
    );
    if (await create({ key, name, ...placement })) onChange(key);
  };
  const handleCreate = (name: string): void => {
    if (name !== "") {
      void createFolder(name);
      return;
    }
    void promptName({
      title: "Folder.Create",
      action: "Create",
      icon: <Icon.Group />,
    }).then(async (next) => {
      if (next != null) await createFolder(next);
    });
  };
  return (
    <Group.SelectSingle
      resourceName="folder"
      value={value ?? NONE}
      onChange={(next: group.Key | null) =>
        onChange(next == null || next === NONE ? undefined : next)
      }
      query={FOLDER_QUERY}
      allowNone
      full="x"
      triggerProps={triggerProps}
      footer={
        <>
          <Menu.Divider />
          {canCreate && (
            <Select.CreateItem<group.Key, group.Group>
              resourceName="folder"
              onCreate={handleCreate}
            />
          )}
          <Select.Item<group.Key> itemKey={NONE} textValue="No folder">
            <Icon.None />
            No folder
          </Select.Item>
        </>
      }
    />
  );
};
