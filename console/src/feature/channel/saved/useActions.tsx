// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, framer, lineplot, ranger } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, Ranger } from "@synnaxlabs/pluto";
import { staticWindow, type TimeRange } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { ChannelView } from "@/platform/channel-view";
import { Framer } from "@/platform/framer";
import { LinePlot } from "@/platform/lineplot";
import { Range } from "@/platform/range";

/** Something to do with a part of the saved data. */
export interface Action {
  key: string;
  name: string;
  icon: ReactElement;
  onClick: () => void;
}

/** @returns what the user can do with the data of the channel in the time range. */
export const useActions = (
  ch: channel.Channel,
  timeRange: TimeRange | undefined,
  onDeleted: () => void,
): Action[] => {
  const createPlot = LinePlot.useCreate();
  const createRange = Range.useCreateModal();
  const download = Framer.useDownloadModal();
  const deleteData = Framer.useDeleteDataModal();
  const handleError = Status.useErrorHandler();
  const canPlot = Access.useCreateGranted(lineplot.TYPE_RESOURCE_ID);
  const canCreateRange = Access.useCreateGranted(ranger.TYPE_RESOURCE_ID);
  const canDelete = Access.useDeleteGranted(framer.resourceID(String(ch.key)));
  if (timeRange == null) return [];
  const { name, project } = ch;
  const channels = [ch.key];
  const actions: Action[] = [];
  if (canPlot && ChannelView.of(ch) === "plot")
    actions.push({
      key: "plot",
      name: "Plot",
      icon: <Icon.LinePlot />,
      onClick: () =>
        createPlot({
          project,
          name,
          channels: { y1: channels },
          ranges: [{ variant: "window", window: staticWindow(timeRange) }],
        }),
    });
  if (canCreateRange)
    actions.push({
      key: "createRange",
      name: "Create range",
      icon: <Ranger.CreateIcon />,
      onClick: () =>
        handleError(async () => {
          await createRange({ timeRange: timeRange.string });
        }, "Failed to create range"),
    });
  if (Framer.isDownloadable(ch))
    actions.push({
      key: "downloadData",
      name: "Download data",
      icon: <Icon.DownloadData />,
      onClick: () => download({ channels, timeRanges: [timeRange], name }),
    });
  if (canDelete)
    actions.push({
      key: "deleteData",
      name: "Delete data",
      icon: <Icon.Delete />,
      onClick: () => deleteData({ channels, timeRange, onDeleted }),
    });
  return actions;
};
