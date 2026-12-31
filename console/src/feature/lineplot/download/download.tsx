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
 * @returns a line to export for each line of the plot. A deleted channel is left out,
 * since the Core fails a read of one.
 */
export const useLines = (key: string): Line[] => {
  const yChannels = LinePlot.useLines({ key }).map(({ yChannel }) => yChannel);
  const xChannel = LinePlot.useXAxisChannel({ key, axisKey: "x1" }) ?? 0;
  const deleted = Channel.useDeletedKeys([xChannel, ...yChannels]);
  const live = (ch: channel.Key) => (deleted.has(ch) ? 0 : ch);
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

/**
 * @returns a download on the time that the plot shows, of the channels given, or of
 * every line of the plot.
 */
export const usePlot = (key: string): ((channels?: channel.Channel[]) => void) => {
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  const download = use();
  const openModal = Framer.useDownloadModal();
  const lines = useLines(key);
  const ranges = LinePlot.useRanges({ key });
  const name = LinePlot.useName({ key });
  const windows = Session.Range.useResolveWindows(ranges);
  const relative = LinePlot.isRelative(LinePlot.useXAxis({ key, axisKey: "x1" }));
  const breaksHidden = Session.LinePlot.useSelectBreaksHidden({ key });
  const openBreaks = Session.LinePlot.useSelectOpenBreaks({ key });
  return (channels) =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const live = windows.some((w) => w.variant === "dynamic");
      // A live window ends at the newest sample of the lines, or now with none.
      const newest = live ? await Framer.readNewest(client, channelsOf(lines)) : null;
      const end = newest ?? TimeStamp.now();
      let timeRanges: TimeRange[] = [];
      // Relative time shows each range apart, with no breaks and no live window.
      if (relative)
        timeRanges = windows
          .filter((w) => w.variant === "static")
          .map((w) => resolveWindow(w, end));
      else if (!breaksHidden)
        timeRanges = LinePlot.shownSpans(windows, {
          now: TimeStamp.now(),
          newest: end,
          open: openBreaks,
        });
      // A merge of no ranges runs from the end of time back to its start.
      else if (windows.length > 0)
        timeRanges = [TimeRange.merge(...windows.map((w) => resolveWindow(w, end)))];
      if (channels == null) return download({ timeRanges, lines, name });
      openModal({
        timeRanges,
        channels: channels.map((ch) => ch.key),
        name: channels[0].name,
        icon: <Icon.Channel />,
      });
    }, "Failed to download plot data");
};
