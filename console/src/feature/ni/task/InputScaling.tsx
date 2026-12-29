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
  raw?: scale.RawReadings;
}

export interface InputScalingProps<C extends InputChannel> {
  /** The path of the input. */
  path: deep.Target<C>;
  /** The path of the input's scale. */
  scalePath: deep.Target<scale.Key | undefined>;
  /** The path of the input's raw readings. */
  rawPath: deep.Target<scale.RawReadings | undefined>;
  /** The path of the task's channels. */
  channelsPath: deep.Target<C[]>;
  device?: Device.View;
  kind: PortKind<C>;
  /** @returns the symbol of the unit that the input reads in. */
  unitOf: (channel: C) => string | undefined;
  /** @returns the readings that the input expects. */
  rangeOf: (channel: C) => closedBounds.ClosedBounds | undefined;
}

/** The Scaling section of an analog or counter input. */
export const InputScaling = <C extends InputChannel>({
  path,
  scalePath,
  rawPath,
  channelsPath,
  device,
  kind,
  unitOf,
  rangeOf,
}: InputScalingProps<C>): ReactElement => {
  const channel = Form.useFieldValue(path);
  const scales = Scale.keysOf(Form.useFieldValue(channelsPath));
  return (
    <Scale.Section
      path={scalePath}
      rawPath={rawPath}
      channel={channel.channel}
      defaultName={device == null ? channel.name : kind.name(channel, device)}
      unit={unitOf(channel)}
      range={rangeOf(channel)}
      scales={scales}
      tareable
      skipped={channel.disabled}
    />
  );
};
