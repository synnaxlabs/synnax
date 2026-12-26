// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Table } from "@synnaxlabs/pluto";
import { primitive, unique } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { LinePlot } from "@/platform/lineplot";

const channelsOf = (config: Table.Cell.Config): channel.Key[] => {
  if (config.variant === "readout")
    return [config.channel, ...config.sparkline.channels];
  return "stateChannel" in config ? [config.stateChannel] : [];
};

/** Open line plot, for the channels that the cells read, named after the table. */
export const OpenLinePlotItem = (): ReactElement => {
  const { cells } = Table.Menu.useContext();
  const name = Table.useName();
  const configs = Table.useCells({ cellKeys: cells });
  const channels = unique
    .unique([...configs.values()].flatMap(channelsOf))
    .filter((key) => primitive.isNonZero(key));
  return <LinePlot.OpenItem channels={channels} name={name} />;
};
