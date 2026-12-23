// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, lineplot } from "@synnaxlabs/client";
import { createOldChannels } from "@synnaxlabs/client/testutil";
import { box, TimeRange, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { LinePlot } from "@/feature/lineplot";
import {
  client,
  ContentInPointer,
  createPreloadedState,
  createStubRegistry,
  openPlotMenu,
  openRangeStripMenu,
  renderLinePlot,
  STUB_REGISTRY,
} from "@/feature/lineplot/testutil";

await LinePlot.TABS[lineplot.TYPE_RESOURCE_ID.type].Content.preload();

const TIME_RANGE = new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(5));

// Creates a float64 channel on a new index channel.
const createDataChannel = async () => {
  const [index] = await createOldChannels(client, [
    {
      name: uniqueName("lp_menu_time"),
      dataType: DataType.TIMESTAMP,
      isIndex: true,
    },
  ]);
  return (
    await createOldChannels(client, [
      {
        name: uniqueName("lp_menu_data"),
        dataType: DataType.FLOAT64,
        index: index.key,
      },
    ])
  )[0];
};

describe("LinePlot context menu", () => {
  it("should download the selected region with the plotted channels", async () => {
    const data = await createDataChannel();
    const name = uniqueName("plot");
    await renderLinePlot(ContentInPointer, {
      linePlot: { name, channels: { y1: [data.key] } },
      additionalRegistry: createStubRegistry({
        x1Bounds: {
          lower: Number(TIME_RANGE.start.valueOf()),
          upper: Number(TIME_RANGE.end.valueOf()),
        },
      }),
      preloadedState: (key) =>
        createPreloadedState(key, {
          selection: { box: box.construct({ x: 0.25, y: 0.25 }, { x: 0.5, y: 0.5 }) },
        }),
    });
    openPlotMenu();
    fireEvent.click(await screen.findByText("Download region"));
    expect(await screen.findByText(`Download data for ${name}`)).toBeDefined();
    expect(await screen.findByText(data.name)).toBeDefined();
  });

  it("should download a range of the strip with the plotted channels", async () => {
    const data = await createDataChannel();
    const range = await client.ranges.create({
      name: uniqueName("lp_menu_range"),
      timeRange: TIME_RANGE,
    });
    await renderLinePlot(ContentInPointer, {
      linePlot: { channels: { y1: [data.key] } },
      additionalRegistry: createStubRegistry({
        hoveredRange: { ...range.payload, viewport: { lower: 0.25, upper: 0.75 } },
      }),
      preloadedState: (key) => createPreloadedState(key),
    });
    openRangeStripMenu();
    fireEvent.click(await screen.findByText("Download data"));
    expect(await screen.findByText(`Download data for ${range.name}`)).toBeDefined();
    expect(await screen.findByText(data.name)).toBeDefined();
  });

  it("should leave the default T0 of a range alone on a save with no edit", async () => {
    const data = await createDataChannel();
    const range = await client.ranges.create({
      name: uniqueName("lp_menu_range"),
      timeRange: TIME_RANGE,
    });
    await renderLinePlot(ContentInPointer, {
      linePlot: {
        channels: { y1: [data.key] },
        ranges: [{ variant: "key", key: range.key }],
        axes: { x1: { key: "x1", kind: { type: "time", mode: "relative" } } },
      },
      additionalRegistry: STUB_REGISTRY,
      preloadedState: (key) => createPreloadedState(key),
    });
    const openRangeMenu = async () =>
      fireEvent.contextMenu(await screen.findByText(range.name));
    await openRangeMenu();
    fireEvent.click(await screen.findByText("Set T0..."));
    fireEvent.click(await screen.findByText("Save"));
    await waitFor(() => expect(screen.queryByText("Save")).toBeNull());
    await openRangeMenu();
    expect(await screen.findByText("Set T0...")).toBeDefined();
    expect(screen.queryByText("Reset T0")).toBeNull();
  });
});
