// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, query } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Channel, Table } from "@synnaxlabs/pluto";
import { primitive, unique } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { LinePlot } from "@/platform/lineplot";

const channelsOf = (config: Table.Cell.Config): channel.Key[] => {
  if (config.variant === "readout")
    return [config.channel, ...config.sparkline.channels];
  return "stateChannel" in config ? [config.stateChannel] : [];
};

/**
 * Open line plot, for cells that read a numeric channel. It opens a new line plot of
 * the numeric channels that the cells read, named after the table. Renders nothing
 * otherwise.
 */
export const OpenLinePlotItem = (): ReactElement | null => {
  const { cells } = Table.Menu.useContext();
  const name = Table.useName();
  const configs = Table.useCells({ cellKeys: cells });
  const channels = unique
    .unique([...configs.values()].flatMap(channelsOf))
    .filter((key) => primitive.isNonZero(key));
  const { data } = Channel.useResultMultiple(
    channels.length === 0 ? null : query.keysRequest(channels),
  );
  const createPlot = LinePlot.useCreate();
  const numeric = (data ?? [])
    .filter((ch) => ch.dataType.isNumeric)
    .map((ch) => ch.key);
  if (numeric.length === 0) return null;
  return (
    <Menu.Item
      itemKey="openLinePlot"
      onClick={() => createPlot({ name, channels: { y1: numeric } })}
    >
      <Icon.LinePlot />
      Open line plot
    </Menu.Item>
  );
};
