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
import { Channel } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { useCreate } from "@/platform/lineplot/useCreate";

export interface OpenItemProps {
  /** The channels to plot. The plot leaves out each one that is not numeric. */
  channels: channel.Key[];
  /** The name of the new line plot. */
  name: string;
}

/**
 * Open line plot, a menu item that opens a new line plot of the channels, in their
 * project. Renders nothing when no channel is numeric.
 */
export const OpenItem = ({ channels, name }: OpenItemProps): ReactElement | null => {
  const { data } = Channel.useResultMultiple(
    channels.length === 0 ? null : query.keysRequest(channels),
  );
  const createPlot = useCreate();
  const numeric = (data ?? []).filter((ch) => ch.dataType.isNumeric);
  if (numeric.length === 0) return null;
  // The Core refuses a plot outside the project of its channels.
  const project = numeric.find((ch) => ch.project != null)?.project;
  const y1 = numeric.map(({ key }) => key);
  return (
    <Menu.Item
      itemKey="openLinePlot"
      onClick={() => createPlot({ project, name, channels: { y1 } })}
    >
      <Icon.LinePlot />
      Open line plot
    </Menu.Item>
  );
};
