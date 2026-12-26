// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, log, panel, type resource } from "@synnaxlabs/client";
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

export interface OpenOptions {
  /** Opens a new plot or log even when one that fits has focus. */
  newView?: boolean;
}

/**
 * Returns a handler that opens a channel in a visualization. A video channel goes to a
 * new video view. Any other channel goes to a focused log the user can edit. Otherwise,
 * the channel goes to the focused plot that fits it, or a new plot or log. A channel of
 * another project always goes to a new view, in its own project.
 */
export const use = (): ((
  resource: resource.Resource,
  options?: OpenOptions,
) => void) => {
  const client = Synnax.use();
  const openInProject = Panel.useOpenInProject();
  const getFocusedTab = Session.Panel.useGetFocusedTab();
  const getSelectedPanel = Session.Panel.useGetSelected();
  const getSelectedProject = Session.Project.useGetSelected();
  const store = Session.useStore();
  const handleError = Status.useErrorHandler();
  const createPlot = LinePlot.useCreate();
  const createVideo = Video.useCreate();
  return (item, { newView = false } = {}) => {
    if (client == null) return;
    const channelKey = Number(item.id.key);
    handleError(async () => {
      const ch = await client.channels.retrieve(channelKey);
      const view = viewOf(ch);
      const selected = getSelectedProject();
      const project = ch.project ?? selected;
      if (view === "video") {
        createVideo({ project, channel: channelKey });
        return;
      }
      const focusedTab = getFocusedTab();
      const panelKey = getSelectedPanel();
      const reuse = !newView && project === selected;
      if (reuse && focusedTab != null && panelKey != null) {
        const doc = await client.panels.retrieve(panelKey);
        const tab = panel.findTab(doc.root, focusedTab);
        if (tab?.variant === "resource") {
          const { resource: id } = tab;
          if (id.type === "log") {
            const editable = await client.access.granted.retrieve(
              await client.users.current.retrieve(),
              { objects: id, action: "update" },
            );
            if (editable) {
              await Log.addChannelsToActiveLog(client, id.key, [channelKey]);
              return;
            }
          } else if (view === "plot" && id.type === "lineplot") {
            await LinePlot.addChannelsToActivePlot(client, id.key, [channelKey]);
            return;
          }
        }
      }
      if (view === "log") {
        const { key } = await client.logs.create(
          { project, name: "Log", channels: [{ channel: channelKey }] },
          { renameIfTaken: true },
        );
        store.dispatch(Session.Log.create({ key }));
        openInProject({ resource: log.resourceID(key), project });
        return;
      }
      createPlot({ project, channels: { y1: [channelKey] } });
    }, "Failed to open channel");
  };
};
