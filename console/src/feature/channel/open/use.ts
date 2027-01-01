// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, panel, type resource } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { LinePlot as PLinePlot, Synnax } from "@synnaxlabs/pluto";
import { DataType } from "@synnaxlabs/x";

import { LinePlot } from "@/platform/lineplot";
import { Log } from "@/platform/log";
import { Panel } from "@/platform/panel";
import { Video } from "@/platform/video";
import { Session } from "@/session";

/** A visualization that a channel can open in. */
export type View = "plot" | "log" | "video";

/**
 * Returns the visualization that a channel opens in. A video view shows a video
 * channel. A log shows the samples of a virtual channel that no calculation writes, a
 * timestamp channel, and a channel whose data type a plot cannot draw. A calculated
 * channel plots like a stored one.
 */
export const viewOf = ({
  virtual,
  calculated,
  dataType,
}: Pick<channel.Payload, "virtual" | "calculated" | "dataType">): View => {
  if (dataType.equals(DataType.VIDEO)) return "video";
  const inLog =
    dataType.equals(DataType.TIMESTAMP) ||
    (virtual && !calculated) ||
    PLinePlot.UNPLOTTABLE_DATA_TYPES.some((t) => t.equals(dataType));
  return inLog ? "log" : "plot";
};

/**
 * Returns the view in focus that a channel goes to: a log takes every channel but a
 * video, and a plot takes the channels that it can draw.
 */
export const targetOf = (
  view: View,
  focused?: resource.ID,
): Exclude<View, "video"> | undefined => {
  if (view === "video") return undefined;
  if (focused?.type === "log") return "log";
  return view === "plot" && focused?.type === "lineplot" ? "plot" : undefined;
};

export interface OpenOptions {
  /** Creates a plot, log, or video view for the channel, whatever has the focus. */
  newView?: boolean;
}

/**
 * Returns a handler that opens a channel. The channel goes to the focused plot or log
 * when it fits there and the user can edit it. Otherwise, the page of the channel
 * opens. A schematic or a table never changes, because the user must choose the place
 * on it. A channel of another project opens in its own project.
 */
export const use = (): ((
  resource: resource.Resource,
  options?: OpenOptions,
) => void) => {
  const client = Synnax.use();
  const getFocusedTab = Session.Panel.useGetFocusedTab();
  const getSelectedPanel = Session.Panel.useGetSelected();
  const getSelectedProject = Session.Project.useGetSelected();
  const handleError = Status.useErrorHandler();
  const createPlot = LinePlot.useCreate();
  const createLog = Log.useCreate();
  const createVideo = Video.useCreate();
  const openInProject = Panel.useOpenInProject();
  return (item, { newView = false } = {}) => {
    if (client == null) return;
    const key = Number(item.id.key);
    handleError(async () => {
      const ch = await client.channels.retrieve(key);
      const view = viewOf(ch);
      const selected = getSelectedProject();
      const project = ch.project ?? selected;
      if (newView) {
        if (view === "video") createVideo({ project, channel: key });
        else if (view === "log") createLog({ project, channels: [{ channel: key }] });
        else createPlot({ project, channels: { y1: [key] } });
        return;
      }
      const tabKey = getFocusedTab();
      const panelKey = getSelectedPanel();
      if (project === selected && tabKey != null && panelKey != null) {
        const tab = panel.findTab(
          (await client.panels.retrieve(panelKey)).root,
          tabKey,
        );
        const focused = tab?.variant === "resource" ? tab.resource : undefined;
        const target = targetOf(view, focused);
        if (focused != null && target != null) {
          const editable = await client.access.granted.retrieve(
            await client.users.current.retrieve(),
            { objects: focused, action: "update" },
          );
          if (editable) {
            if (target === "log")
              await Log.addChannelsToActiveLog(client, focused.key, [key]);
            else await LinePlot.addChannelsToActivePlot(client, focused.key, [key]);
            return;
          }
        }
      }
      openInProject({ resource: channel.resourceID(key), project: ch.project });
    }, "Failed to open channel");
  };
};
