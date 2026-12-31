// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { group } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { Group } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

export interface FolderProps extends Pick<Text.TextProps, "className"> {
  group: group.Key;
}

/** The folders above an item, joined as the path of a channel joins them. */
export const Folder = ({ group: key, className }: FolderProps): ReactElement | null => {
  const { data } = Group.useResultAncestors({ keys: [key] });
  if (data == null) return null;
  const groups = new Map(data.map((g) => [g.key, g]));
  const names: string[] = [];
  for (
    let g = groups.get(key);
    g != null;
    g = g.parent == null ? undefined : groups.get(g.parent.key)
  )
    names.unshift(g.name);
  return (
    <Text.Text level="small" color={9} overflow="fade" className={className}>
      {names.join("/")}
    </Text.Text>
  );
};
