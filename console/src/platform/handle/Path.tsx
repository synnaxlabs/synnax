// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/handle/Path.css";

import type { group } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Group } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";

export interface PathProps {
  /** The path of the record. Nothing shows until it is known. */
  path: string | undefined;
}

/** The path of a record, which goes under its name. A click copies it. */
export const Path = ({ path }: PathProps): ReactElement | null =>
  path == null ? null : (
    <Button.Copy
      text={path}
      variant="text"
      size="small"
      textColor={9}
      tooltip="Copy path"
      className={CSS.B("handle-path")}
    >
      <Icon.Copy />
      <Text.Text
        el="span"
        level="small"
        variant="code"
        overflow="fade"
        className={CSS.BE("handle-path", "text")}
      >
        {path}
      </Text.Text>
    </Button.Copy>
  );

export interface GroupedPathProps {
  record: { handle: string; group?: group.Key };
}

/** The {@link Path} of a record that a folder can hold. */
export const GroupedPath = ({
  record: { handle, group: key },
}: GroupedPathProps): ReactElement => {
  const { data } = Group.useResultAncestors(key == null ? null : { keys: [key] });
  return <Path path={key == null ? handle : pathIn(data ?? [], key, handle)} />;
};

/** @returns undefined when groups lack a folder above the record. */
const pathIn = (
  groups: group.Group[],
  key: group.Key,
  handle: string,
): string | undefined => {
  const byKey = new Map(groups.map((g) => [g.key, g]));
  const path = [handle];
  let next: string | undefined = key;
  while (next != null) {
    const folder = byKey.get(next);
    if (folder == null) return undefined;
    path.unshift(folder.handle);
    // A folder at the top of a project has the project as its parent.
    next = folder.parent?.type === "group" ? folder.parent.key : undefined;
    byKey.delete(folder.key);
  }
  return path.join(".");
};
