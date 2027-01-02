// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { Access } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Channel } from "@/platform/channel";
import { Empty } from "@/platform/empty";

export interface NoChannelsProps {
  message?: string;
}

/** The empty state of a list of channels. It offers to create one. */
export const NoChannels = ({
  message = "No channels",
}: NoChannelsProps): ReactElement => {
  const granted = Access.useCreateGranted(channel.TYPE_RESOURCE_ID);
  const create = Channel.useCreateModal();
  return (
    <Empty.Action
      message={message}
      action={granted ? "Create channel" : undefined}
      onClick={() => create()}
    />
  );
};
