// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import type { deep } from "@synnaxlabs/x";

import { CSS } from "@/platform/css";
import { ChannelName, type ChannelNameProps } from "@/platform/task/ChannelName";
import { getChannelNameID } from "@/platform/task/getChannelNameID";

export interface WriteChannelNamesProps extends Omit<
  ChannelNameProps,
  "channel" | "id" | "namePath" | "path"
> {
  cmdChannel: channel.Key;
  cmdPath: deep.Target<channel.Key>;
  cmdNamePath: deep.Target<string | undefined>;
  stateChannel: channel.Key;
  statePath: deep.Target<channel.Key>;
  stateNamePath: deep.Target<string | undefined>;
  itemKey: string;
}

export const WriteChannelNames = ({
  cmdChannel,
  cmdPath,
  cmdNamePath,
  stateChannel,
  statePath,
  stateNamePath,
  itemKey,
  ...rest
}: WriteChannelNamesProps) => (
  <>
    <ChannelName
      {...rest}
      channel={cmdChannel}
      id={getChannelNameID(itemKey, "cmd")}
      path={cmdPath}
      namePath={cmdNamePath}
    />
    <ChannelName
      {...rest}
      channel={stateChannel}
      className={CSS.B("state-channel")}
      path={statePath}
      namePath={stateNamePath}
      id={getChannelNameID(itemKey, "state")}
    />
  </>
);
