// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Channel } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Handle } from "@/platform/handle";

export interface PathProps {
  channel: channel.Channel;
}

/**
 * The path that Arc, calculations, and scripts name the channel by. A channel in a
 * folder that the user cannot retrieve has none.
 */
export const Path = ({ channel: { key, group, handle } }: PathProps): ReactElement => {
  const { data } = Channel.useResult(group == null ? null : { key, includePath: true });
  return <Handle.Path path={group == null ? handle : data?.path} />;
};
