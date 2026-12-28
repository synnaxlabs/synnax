// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, scale } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import type { closedBounds, deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import type { Device } from "@/feature/ni/device";
import type { PortKind } from "@/feature/ni/task/ports";
import { Scale } from "@/platform/scale";
import type { Task } from "@/platform/task";

interface InputChannel extends Task.Channel {
  channel: channel.Key;
  name: string;
  scale?: scale.Key;
}

export interface InputScalingProps<C extends InputChannel> {
  /** The input. */
  channel: C;
  /** The path of the input's scale. */
  path: deep.Target<scale.Key | undefined>;
  /** The path of the task's channels. */
  channelsPath: deep.Target<C[]>;
  device?: Device.View;
  kind: PortKind<C>;
  /** The symbol of the unit that the input reads in. */
  unit?: string;
  /** The readings that the input expects. */
  range?: closedBounds.ClosedBounds;
}

/** The Scaling section of an analog or counter input. */
export const InputScaling = <C extends InputChannel>({
  channel,
  path,
  channelsPath,
  device,
  kind,
  unit,
  range,
}: InputScalingProps<C>): ReactElement => {
  const scales = Scale.keysOf(Form.useFieldValue(channelsPath));
  return (
    <Scale.Section
      path={path}
      channel={channel.channel}
      defaultName={device == null ? channel.name : kind.name(channel, device)}
      unit={unit}
      range={range}
      scales={scales}
    />
  );
};
