// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/channel/Folder.css";

import type { channel } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { useResult } from "@/channel/queries";
import { CSS } from "@/css";

/**
 * @returns the names of the folders on the channel's path, joined as the path joins
 * them, or undefined for a channel at the top or with no path.
 */
const folderOf = ({ name, path }: channel.Channel): string | undefined =>
  path == null || path === name
    ? undefined
    : path.slice(0, path.length - name.length - 1);

const CLASS = CSS.BE("channel", "folder");

const PathFolder = ({ channel: ch }: FolderProps): ReactElement | null => {
  const folder = folderOf(ch);
  if (folder == null) return null;
  return (
    <Text.Text level="small" color={9} overflow="fade" className={CLASS}>
      {folder}
    </Text.Text>
  );
};

const ReadFolder = ({ channel: ch }: FolderProps): ReactElement => {
  const { data } = useResult({ key: ch.key, includePath: true });
  return <PathFolder channel={data ?? ch} />;
};

export interface FolderProps {
  channel: channel.Channel;
}

/**
 * Shows the folders of a channel's path, to follow its name, so two channels of one
 * name differ. Shows nothing for a channel at the top. A channel that came without its
 * path, such as a cached one, shows at once and reads its path on its own.
 */
export const Folder = ({ channel: ch }: FolderProps): ReactElement =>
  ch.group != null && ch.path === undefined ? (
    <ReadFolder channel={ch} />
  ) : (
    <PathFolder channel={ch} />
  );
