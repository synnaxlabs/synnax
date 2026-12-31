// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { primitive, unit } from "@synnaxlabs/x";

import { Channel } from "@/channel";

/**
 * @returns the unit that the numbers of a channel show in when a person asks for units,
 * by the unit that the channel has now. A sample can be in another unit, so a number on
 * screen takes its unit from its sample once it has one.
 */
export const useUnit = (channel: channel.Key, units: string = ""): unit.Shown => {
  const { data = "" } = Channel.useResultUnit(
    primitive.isZero(channel) ? null : { key: channel },
  );
  return unit.show(data, units);
};
