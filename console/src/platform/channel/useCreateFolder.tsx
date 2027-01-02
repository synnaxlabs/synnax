// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type group, project } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { type Flux, Group } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";

import { Modals } from "@/platform/modals";

export interface UseCreateFolderProps {
  /** The project to create the folder at the top of. Without it, it is global. */
  project?: project.Key;
  onCreate: (key: group.Key) => void;
}

/**
 * @returns a function that creates a folder of channels with the name, and that asks
 * for the name when it is empty.
 */
export const useCreateFolder = ({
  project: projectKey,
  onCreate,
}: UseCreateFolderProps): ((name: string) => void) => {
  const promptName = Modals.useRename();
  const { updateAsync: create } = Group.useCreate();
  const createFolder = async (name: string): Promise<void> => {
    const key = uuid.create();
    const parent = projectKey == null ? undefined : project.resourceID(projectKey);
    const save = async (name: string, opts?: Flux.UpdateOptions): Promise<boolean> =>
      await create(
        { key, name, scope: "channel", ...(parent != null && { parent }) },
        opts,
      );
    const created =
      name !== ""
        ? await save(name)
        : (await promptName({
            title: "Folder.Create",
            action: "Create",
            icon: <Icon.Group />,
            save,
          })) != null;
    if (created) onCreate(key);
  };
  return (name) => void createFolder(name);
};
