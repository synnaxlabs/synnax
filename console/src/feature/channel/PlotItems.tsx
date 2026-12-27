// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, lineplot } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, Synnax } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Open } from "@/feature/channel/open";
import { LinePlot } from "@/platform/lineplot";
import { Log } from "@/platform/log";
import { Panel } from "@/platform/panel";
import { Video } from "@/platform/video";

/** One plot with more lines than this is slow to read and to draw. */
const MAX_LINES = 100;

export interface PlotItemsProps {
  channels: channel.Channel[];
  /** Leaves out the item that opens a new plot, log, or video view. */
  newHidden: boolean;
}

/**
 * Shows the channels in a new view, or adds them to a plot of the panel. A selection
 * plots the channels that a plot can draw, and leaves out the rest, such as timestamps.
 */
export const PlotItems = ({
  channels,
  newHidden,
}: PlotItemsProps): ReactElement | null => {
  const client = Synnax.use();
  const canPlot = Access.useCreateGranted(lineplot.TYPE_RESOURCE_ID);
  const createPlot = LinePlot.useCreate();
  const createLog = Log.useCreate();
  const createVideo = Video.useCreate();
  const openResource = Panel.useOpenResourceAsync();
  const handleError = Status.useErrorHandler();
  if (!canPlot) return null;
  const [first] = channels;
  const project = channels.every((ch) => ch.project === first.project)
    ? first.project
    : undefined;
  const keysIn = (view: Open.View): channel.Key[] =>
    channels.filter((ch) => Open.viewOf(ch.payload) === view).map(({ key }) => key);
  const plotted = keysIn("plot");
  if (plotted.length > 0) {
    const tooMany = plotted.length > MAX_LINES;
    return (
      <>
        {!newHidden && (
          <Menu.Item
            itemKey="plot"
            disabled={tooMany}
            tooltip={tooMany ? `One plot shows up to ${MAX_LINES} channels` : undefined}
            tooltipLocation="right"
            onClick={() => createPlot({ project, channels: { y1: plotted } })}
          >
            <Icon.LinePlot />
            Plot
          </Menu.Item>
        )}
        {!tooMany && (
          <LinePlot.AddToPlot
            isAdded={({ channels: { y1 } }) => plotted.every((key) => y1.includes(key))}
            onAdd={(plot) =>
              handleError(async () => {
                if (client == null) return;
                await LinePlot.addChannelsToActivePlot(client, plot, plotted);
                await openResource(lineplot.resourceID(plot));
              }, "Failed to add channels to plot")
            }
          />
        )}
      </>
    );
  }
  if (newHidden) return null;
  const logged = keysIn("log");
  if (logged.length > 0)
    return (
      <Menu.Item
        itemKey="log"
        onClick={() =>
          createLog({ project, channels: logged.map((key) => ({ channel: key })) })
        }
      >
        <Icon.Log />
        Log
      </Menu.Item>
    );
  if (channels.length > 1) return null;
  return (
    <Menu.Item
      itemKey="video"
      onClick={() => createVideo({ project, channel: first.key })}
    >
      <Icon.Video />
      Video
    </Menu.Item>
  );
};
