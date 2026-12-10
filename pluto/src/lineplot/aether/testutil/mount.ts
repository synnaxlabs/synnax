// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { type box, sleep, TimeSpan, TimeStamp } from "@synnaxlabs/x";

import type { aether } from "@/aether/aether";
import type { aetherTest } from "@/aether/testutil";
import { lineplot } from "@/lineplot/aether";
import { telem } from "@/telem/aether";
import { line } from "@/vis/line/aether";

/** Every line plot component and the line, so a spec can add any child of a plot. */
export const REGISTRY: aether.ComponentRegistry = {
  ...lineplot.REGISTRY,
  ...line.REGISTRY,
};

export interface MountProps {
  driver: aetherTest.Driver;
  /** The path that the plot mounts under. It must supply a line GL context. */
  parent: string[];
  /** One line draws each channel against its own time. */
  channels: channel.Key[];
  data: Omit<telem.ChannelDataProps, "channel">;
  container: box.Box;
  viewport: box.Box;
}

export interface MountedPlot {
  path: string[];
  lines: line.Line[];
  setViewport: (viewport: box.Box) => void;
  /**
   * Calls frame until every line holds everything its view draws.
   * @throws {Error} if the lines do not settle within 60 seconds.
   */
  settle: (frame: () => void) => Promise<void>;
}

/**
 * Mounts a line plot with a bottom x axis, a left y axis, and one line for each
 * channel. The stack must hold {@link REGISTRY} and a telem factory that can read
 * the channels.
 */
export const mount = ({
  driver,
  parent,
  channels,
  data,
  container,
  viewport,
}: MountProps): MountedPlot => {
  const path = [...parent, "plot"];
  const setViewport = (next: box.Box): void =>
    driver.update(path, lineplot.LinePlot.TYPE, {
      container,
      viewport: next,
      grid: {},
    });
  setViewport(viewport);
  const xAxis = [...path, "x1"];
  const yAxis = [...xAxis, "y1"];
  driver.update(xAxis, lineplot.XAxis.TYPE, { location: "bottom" });
  driver.update(yAxis, lineplot.YAxis.TYPE, { location: "left" });
  const lines = channels.map((key) => {
    const linePath = [...yAxis, `l${key}`];
    driver.update(linePath, line.Line.TYPE, {
      x: telem.channelData({ ...data, channel: key, time: true }),
      y: telem.channelData({ ...data, channel: key }),
      color: "#ff0000",
    });
    return driver.find<line.Line>(linePath);
  });
  const settle = async (frame: () => void): Promise<void> => {
    const deadline = TimeStamp.now().add(TimeSpan.seconds(60));
    while (TimeStamp.now().before(deadline)) {
      frame();
      if (lines.every((l) => !l.loading && !l.fetching)) return;
      await sleep.sleep(TimeSpan.milliseconds(1));
    }
    throw new Error("plot did not settle");
  };
  return { path, lines, setViewport, settle };
};
