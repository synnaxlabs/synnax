// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, lineplot } from "@synnaxlabs/client";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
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

// Creates a stored float64 channel.
const createDataChannel = async () =>
  (
    await client.channels.create([
      {
        name: uniqueName("lp_menu_data"),
        dataType: DataType.FLOAT64,
      },
    ])
  )[0];

const SELECTION = box.construct({ x: 0.25, y: 0.25 }, { x: 0.5, y: 0.5 });

describe("LinePlot context menu", () => {
  // On a rolling plot the data moves under the box, so the time range at the end of the
  // drag is the one the user selected, not the one under the box now.
  it("should copy the time range stored at the end of the drag", async () => {
    const writeText = stubClipboardWriteText();
    await renderLinePlot(ContentInPointer, {
      additionalRegistry: createStubRegistry({
        x1Bounds: { lower: 6_000_000_000, upper: 7_000_000_000 },
      }),
      preloadedState: (key) =>
        createPreloadedState(key, {
          selection: { box: SELECTION, timeRange: TIME_RANGE.numeric },
        }),
    });
    openPlotMenu();
    fireEvent.click(await screen.findByText("Copy TypeScript time range"));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith("new TimeRange(1000000000, 5000000000)"),
    );
  });

  it("should offer no selection items when no time range is stored", async () => {
    await renderLinePlot(ContentInPointer, {
      additionalRegistry: STUB_REGISTRY,
      preloadedState: (key) =>
        createPreloadedState(key, { selection: { box: SELECTION, timeRange: null } }),
    });
    openPlotMenu();
    expect(await screen.findByText("Reload Console")).toBeDefined();
    expect(screen.queryByText("Copy TypeScript time range")).toBeNull();
  });

  it("should download the selected region with the plotted channels", async () => {
    const data = await createDataChannel();
    const name = uniqueName("plot");
    await renderLinePlot(ContentInPointer, {
      linePlot: { name, channels: { y1: [data.key] } },
      additionalRegistry: STUB_REGISTRY,
      preloadedState: (key) =>
        createPreloadedState(key, {
          selection: { box: SELECTION, timeRange: TIME_RANGE.numeric },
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
