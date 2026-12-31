// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DisconnectedError } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Channel, LinePlot, Synnax } from "@synnaxlabs/pluto";
import { resolveWindow, TimeRange, TimeStamp, unique } from "@synnaxlabs/x";

import { Framer } from "@/platform/framer";
import { Session } from "@/session";

// Line carries only the channels the download pulls. The file names each channel by
// its channel name, never the line's display label, so none is read.
export interface Line {
  channels: { x: channel.Key; y: channel.Key };
}

export interface Params extends Pick<
  Framer.DownloadModalParams,
  "ranges" | "timeRanges" | "name"
> {
  lines: Line[];
}

const channelsOf = (lines: Line[]): channel.Key[] =>
  unique.unique(
    lines.flatMap((l) => [l.channels.y, l.channels.x]).filter((v) => v !== 0),
  );

/**
 * @returns a line to export for each of yChannels, drawn over xChannel. A deleted
 * channel is left out, since the Core fails a read of one.
 */
export const useLines = (xChannel: channel.Key, yChannels: channel.Key[]): Line[] => {
  const deleted = Channel.useDeletedKeys([xChannel, ...yChannels]);
  const live = (key: channel.Key) => (deleted.has(key) ? 0 : key);
  const x = live(xChannel);
  return yChannels.map((y) => ({ channels: { x, y: live(y) } }));
};

export const use = (): ((params: Params) => void) => {
  const openModal = Framer.useDownloadModal();
  return ({ lines, ...params }) =>
    openModal({
      ...params,
      channels: channelsOf(lines),
      icon: <Icon.LinePlot />,
    });
};

/** @returns a line to export for each line of the plot. */
export const usePlotLines = (key: string): Line[] => {
  const derived = LinePlot.useLines({ key });
  const xChannel = LinePlot.useXAxisChannel({ key, axisKey: "x1" });
  return useLines(
    xChannel ?? 0,
    derived.map((d) => d.yChannel),
  );
};

export const usePlot = (key: string): (() => void) => {
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  const download = use();
  const lines = usePlotLines(key);
  const ranges = LinePlot.useRanges({ key });
  const name = LinePlot.useName({ key });
  const windows = Session.Range.useResolveWindows(ranges);
  const breaksHidden = Session.LinePlot.useSelectBreaksHidden({ key });
  const openBreaks = Session.LinePlot.useSelectOpenBreaks({ key });
  return () =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const live = windows.some((w) => w.variant === "dynamic");
      // A live window ends at the newest sample of the lines, or now with none.
      const newest = live ? await Framer.readNewest(client, channelsOf(lines)) : null;
      const end = newest ?? TimeStamp.now();
      // A merge of no ranges runs from the end of time back to its start.
      const timeRanges = breaksHidden
        ? windows.length === 0
          ? []
          : [TimeRange.merge(...windows.map((w) => resolveWindow(w, end)))]
        : LinePlot.shownSpans(windows, {
            now: TimeStamp.now(),
            newest: end,
            open: openBreaks,
          });
      download({ timeRanges, lines, name });
    }, "Failed to download plot data");
};
