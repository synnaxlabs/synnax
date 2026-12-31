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
 * @returns the handles of the folders on the channel's path, joined as the path joins
 * them, or undefined for a channel at the top or with no path.
 */
const folderOf = ({ handle, path }: channel.Channel): string | undefined =>
  path == null || path === handle
    ? undefined
    : path.slice(0, path.length - handle.length - 1);

// A channel at the top has no path to read.
const hasPath = ({ group, path }: channel.Channel): boolean =>
  group == null || path !== undefined;

/**
 * @returns the handles of the folders on the path of the channel, joined as the path
 * joins them. Undefined for a channel at the top, and until a path that the channel
 * came without is read.
 */
export const useFolder = (ch: channel.Channel): string | undefined => {
  const { data } = useResult(hasPath(ch) ? null : { key: ch.key, includePath: true });
  return folderOf(data ?? ch);
};

const CLASS = CSS.BE("channel", "folder");

interface NameProps {
  folder?: string;
}

const Name = ({ folder }: NameProps): ReactElement | null => {
  if (folder == null) return null;
  return (
    <Text.Text level="small" color={9} overflow="fade" className={CLASS}>
      {folder}
    </Text.Text>
  );
};

const ReadFolder = ({ channel: ch }: FolderProps): ReactElement => (
  <Name folder={useFolder(ch)} />
);

export interface FolderProps {
  channel: channel.Channel;
}

/**
 * Shows the folders of a channel's path, to follow its name, so two channels of one
 * name differ. Shows nothing for a channel at the top. A channel that came without its
 * path, such as a cached one, shows at once and reads its path on its own.
 */
export const Folder = ({ channel: ch }: FolderProps): ReactElement =>
  hasPath(ch) ? <Name folder={folderOf(ch)} /> : <ReadFolder channel={ch} />;
