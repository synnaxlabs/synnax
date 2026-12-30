// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/ethercat/task/ChannelUsage.css";

import { Form } from "@synnaxlabs/lyra/form";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel, License } from "@synnaxlabs/pluto";
import { type deep, primitive, strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import type { Channel as TaskChannel } from "@/feature/ethercat/task/types";
import { CSS } from "@/platform/css";
import { Task } from "@/platform/task";

export interface ChannelUsageProps {
  /** The path of the channels of the task in the form. */
  path: deep.Target<TaskChannel[]>;
}

/**
 * Says how many channels a deploy creates and how many of the channels that the license
 * allows are in use. Holds an empty line while the counts load, so the form above it
 * keeps its size when they arrive. Renders nothing for a task whose channels use no
 * slave.
 */
export const ChannelUsage = ({ path }: ChannelUsageProps): ReactElement | null => {
  const channels = Form.useFieldValue(path);
  const creates = Task.useNewChannelCount();
  const count = Channel.useResultCountLimited();
  const license = License.useResult({});
  if (channels.every((ch) => primitive.isZero(ch.device))) return null;
  const className = CSS.BE("ethercat-channel-usage", "text");
  const inUse = count.data;
  // A count that fails, as for a user who cannot retrieve channels, leaves it out.
  const loading = inUse == null && count.variant !== "error";
  if (creates == null || license.variant === "loading" || loading)
    return <Text.Text level="small" className={className} />;
  const cap = license.data?.license?.channels ?? 0;
  let message = `Start creates ${creates === 0 ? "no channels" : strings.count(creates, "channel")}`;
  if (inUse == null) message += ".";
  else if (cap === 0) message += `, ${strings.count(inUse, "channel")} in use.`;
  else message += `, ${inUse} of ${strings.count(cap, "channel")} in use.`;
  const over = cap === 0 || inUse == null ? 0 : inUse + creates - cap;
  if (over > 0)
    message += ` Delete ${strings.count(over, "channel")} before you start the task.`;
  return (
    <Text.Text
      level="small"
      color={over > 0 ? undefined : 9}
      status={over > 0 ? "warning" : undefined}
      className={className}
    >
      {message}
    </Text.Text>
  );
};
