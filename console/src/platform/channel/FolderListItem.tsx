// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { group } from "@synnaxlabs/client";
import { List } from "@synnaxlabs/lyra/list";
import { Group } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  FolderHolder,
  type FolderHolderProps,
  GLOBAL,
  useFolderHolder,
} from "@/platform/channel/FolderHolder";

export interface FolderListItemProps
  extends
    Omit<Group.ListItemProps, "endContent" | "disabled">,
    Pick<FolderHolderProps, "home"> {
  /** Disables a folder of another project. A global folder stays open. */
  inProject?: boolean;
}

/** A folder in a list, with the name of its holder when that is not the home. */
export const FolderListItem = (props: FolderListItemProps): ReactElement | null => {
  const folder = List.useItem<group.Key, group.Group>(props.itemKey);
  return folder == null ? null : <Loaded {...props} folder={folder} />;
};

interface LoadedProps extends FolderListItemProps, Pick<FolderHolderProps, "folder"> {}

const Loaded = ({
  folder,
  home,
  inProject = false,
  ...props
}: LoadedProps): ReactElement => {
  const holder = useFolderHolder(folder);
  const isForeign = holder != null && holder !== GLOBAL && holder !== home;
  return (
    <Group.ListItem
      {...props}
      disabled={inProject && isForeign}
      endContent={<FolderHolder folder={folder} home={home} />}
    />
  );
};
