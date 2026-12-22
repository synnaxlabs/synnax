// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Channel, Schematic } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { LinePlot } from "@/platform/lineplot";

/**
 * Open line plot, for one symbol that reads a numeric channel. It opens a new line plot
 * of the numeric channels that the symbol reads, named after the symbol. Renders
 * nothing otherwise.
 */
export const OpenLinePlotItem = (): ReactElement | null => {
  const { target, keys } = Schematic.Menu.useContext();
  const elKey = target === "symbol" ? keys[0] : "";
  const config = Schematic.useElementConfig({ elKey });
  const name = Schematic.useElementName({ elKey });
  const node = config != null && Schematic.Node.isConfig(config) ? config : null;
  const channels = node == null ? [] : Schematic.Node.channelsOf(node);
  const { data } = Channel.useResultMultiple(
    channels.length === 0 ? null : query.keysRequest(channels),
  );
  const createPlot = LinePlot.useCreate();
  const numeric = (data ?? [])
    .filter((ch) => ch.dataType.isNumeric)
    .map((ch) => ch.key);
  if (node == null || numeric.length === 0) return null;
  const handleClick = () =>
    createPlot({
      name: Schematic.nameOf({ name, config: node }),
      channels: { y1: numeric },
    });
  return (
    <Menu.Item itemKey="openLinePlot" onClick={handleClick}>
      <Icon.LinePlot />
      Open line plot
    </Menu.Item>
  );
};
