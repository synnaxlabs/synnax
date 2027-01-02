// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, type project as clientProject } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import { Access, Group } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { FolderListItem } from "@/platform/channel/FolderListItem";
import { BY_NAME, FOLDERS, useFolderFilter } from "@/platform/channel/folders";
import { useCreateFolder } from "@/platform/channel/useCreateFolder";

const QUERY: group.RetrieveMultipleParams = { where: FOLDERS, order: BY_NAME };

/** Selects no folder. As the zero key, it names no group for the select to read. */
const NONE = "";

export interface FolderSelectProps {
  value: group.Key | undefined;
  onChange: (next: group.Key | undefined) => void;
  /**
   * The project of the channel. The select offers its folders and the global ones, and
   * a new folder sits at the top of it. Without it, the channel and a new folder are
   * global.
   */
  project?: clientProject.Key;
  triggerProps?: Group.SelectSingleProps["triggerProps"];
  /** What the trigger shows for no folder. Defaults to "No folder". */
  noneLabel?: string;
}

/** Selects the folder of a channel. */
export const FolderSelect = ({
  value,
  onChange,
  project,
  triggerProps,
  noneLabel,
}: FolderSelectProps): ReactElement => {
  const canCreate = Access.useCreateGranted(group.TYPE_RESOURCE_ID);
  const handleCreate = useCreateFolder({ project, onCreate: onChange });
  const filter = useFolderFilter(project);
  return (
    <Group.SelectSingle
      resourceName="folder"
      value={value ?? NONE}
      onChange={(next: group.Key | null) =>
        onChange(next == null || next === NONE ? undefined : next)
      }
      query={QUERY}
      filter={filter}
      allowNone
      full="x"
      triggerProps={triggerProps}
      footer={
        <>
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
    >
      {({ key, ...rest }) => <FolderListItem key={key} {...rest} home={project} />}
    </Group.SelectSingle>
  );
};
