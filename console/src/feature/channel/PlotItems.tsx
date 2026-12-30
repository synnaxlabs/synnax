// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DisconnectedError, lineplot } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, Synnax } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { ChannelView } from "@/platform/channel-view";
import { LinePlot } from "@/platform/lineplot";
import { Log } from "@/platform/log";
import { Panel } from "@/platform/panel";
import { Video } from "@/platform/video";
import { Session } from "@/session";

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
  const openProject = Session.Project.useSelectOptionalSelected();
  if (!canPlot) return null;
  const [first] = channels;
  const payloads = channels.map(({ payload }) => payload);
  const { project, refusal } = ChannelView.inOneProject(payloads);
  const canAdd = refusal == null && (project == null || project === openProject);
  const keysIn = (view: ChannelView.View): channel.Key[] =>
    channels.filter((ch) => ChannelView.of(ch.payload) === view).map(({ key }) => key);
  const { plotted, refusal: reason } = LinePlot.plan(payloads);
  if (plotted.length > 0) {
    return (
      <>
        {!newHidden && (
          <Menu.Item
            itemKey="plot"
            disabled={reason != null}
            tooltip={reason}
            tooltipLocation="right"
            onClick={() => createPlot({ project, channels: { y1: plotted } })}
          >
            <Icon.LinePlot />
            Plot
          </Menu.Item>
        )}
        {reason == null && canAdd && (
          <LinePlot.AddToPlot
            isAdded={({ channels: { y1 } }) => plotted.every((key) => y1.includes(key))}
            refuse={({ channels: { y1, y2, y3, y4 } }) =>
              new Set([...y1, ...plotted]).size + y2.length + y3.length + y4.length >
              LinePlot.MAX_LINES
                ? LinePlot.TOO_MANY
                : undefined
            }
            onAdd={(plot) =>
              handleError(async () => {
                if (client == null) throw new DisconnectedError();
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
        disabled={refusal != null}
        tooltip={refusal}
        tooltipLocation="right"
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
