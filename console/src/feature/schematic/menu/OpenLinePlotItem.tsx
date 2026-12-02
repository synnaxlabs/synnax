// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Schematic, Synnax } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { LinePlot } from "@/platform/lineplot";

/**
 * Open line plot, for one symbol that reads a channel. It opens a new line plot of the
 * numeric channels that the symbol reads, named after the symbol. Renders nothing
 * otherwise.
 */
export const OpenLinePlotItem = (): ReactElement | null => {
  const { target, keys } = Schematic.Menu.useContext();
  const config = Schematic.useElementConfig({
    elKey: target === "symbol" ? keys[0] : "",
  });
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  const createPlot = LinePlot.useCreate();
  if (config == null || !Schematic.Node.isConfig(config)) return null;
  const channels = Schematic.Node.channelsOf(config);
  if (channels.length === 0) return null;
  const label = "label" in config ? config.label.label : "";
  const handleClick = () =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const retrieved = await client.channels.retrieve(channels);
      createPlot({
        name: label === "" ? "Line plot" : label,
        channels: {
          y1: retrieved.filter((ch) => ch.dataType.isNumeric).map((ch) => ch.key),
        },
      });
    }, "Failed to open line plot");
  return (
    <Menu.Item itemKey="openLinePlot" onClick={handleClick}>
      <Icon.LinePlot />
      Open line plot
    </Menu.Item>
  );
};
