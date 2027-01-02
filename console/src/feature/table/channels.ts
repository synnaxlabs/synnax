// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Readout, type Table } from "@synnaxlabs/pluto";

/** @returns the channels that the cell shows. A hidden sparkline draws none. */
export const readsOf = (config: Table.Cell.Config): channel.Key[] => {
  if ("stateChannel" in config) return [config.stateChannel];
  if (config.variant !== "readout") return [];
  const { channel, sparkline } = config;
  if (!sparkline.visible) return [channel];
  return [channel, ...sparkline.channels.slice(0, Readout.MAX_SPARKLINE_CHANNELS)];
};
