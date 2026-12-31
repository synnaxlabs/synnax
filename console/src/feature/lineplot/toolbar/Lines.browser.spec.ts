// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  color,
  DataType,
  lineplot,
  type ranger,
} from "@synnaxlabs/client";
import { dynamicWindow, staticWindow, TimeRange, TimeSpan } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  client,
  createPreloadedState,
  pickNamedColor,
  renderLinePlot,
} from "@/feature/lineplot/testutil";
import { Toolbar } from "@/feature/lineplot/toolbar";
import { findDownloadDialog } from "@/platform/framer/testutil";
import { findButton } from "@/platform/modals/testutil";
import {
  captureBrowserDownloads,
  dragHandle,
  findDialogTriggerByText,
  findIconButton,
  getBySelector,
  getIconButton,
  isPlutoDisabled,
  queryIcon,
  queryIconButton,
} from "@/testutil";

const RECENT: ranger.Ref = {
  variant: "window",
  window: dynamicWindow(TimeSpan.seconds(30)),
};

const createChannel = async (): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("plot_ch"),
    dataType: DataType.TIMESTAMP,
  });

// renderLinesTab renders the lines tab of a plot of a new index channel against x, a
// value channel, or against time when x is undefined.
const renderLinesTab = async (x?: channel.Channel) => {
  const ch = await createChannel();
  const name = uniqueName("plot");
  const handle = await renderLinePlot(Toolbar, {
    linePlot: {
      name,
      channels: { x1: x?.key, y1: [ch.key] },
      axes: { x1: { key: "x1", kind: lineplot.xAxisKindOf(x?.dataType) } },
      ranges: [RECENT],
    },
    preloadedState: (key) => createPreloadedState(key),
  });
  fireEvent.click(await screen.findByText("Lines"));
  const lineKey = lineplot.lineKey(
    handle.key,
    { yAxis: "y1", yChannel: ch.key },
    x?.key,
  );
  return { ...handle, ch, lineKey };
};

describe("lineplot download with plotted lines", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("resolves static and dynamic ranges and downloads the line channels", async () => {
    const downloads = captureBrowserDownloads();
    const ch = await createChannel();
    const name = uniqueName("plot");
    const { result } = await renderLinePlot(Toolbar, {
      linePlot: {
        name,
        channels: { y1: [ch.key] },
        ranges: [
          RECENT,
          {
            variant: "window",
            window: staticWindow(new TimeRange(0, 1_000_000_000)),
          },
        ],
      },
      preloadedState: (key) => createPreloadedState(key),
    });
    await screen.findByText("Data");
    fireEvent.click(getIconButton(result.container, "download-data"));
    await findDownloadDialog();
    await waitFor(() => expect(isPlutoDisabled(findButton("Download"))).toBe(false));
    fireEvent.click(findButton("Download"));
    await waitFor(() => expect(downloads.anchors).toHaveLength(1));
    expect(downloads.anchors[0].download).toBe(`${name}.csv`);
  });
});

describe("lineplot/toolbar/Lines", () => {
  it("persists a line label override to the server", async () => {
    const { key, lineKey, ch } = await renderLinesTab();
    await screen.findByText("Min/max");
    const input = await screen.findByDisplayValue(ch.name);
    fireEvent.change(input, { target: { value: "My Line" } });
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.lines.find((l) => l.key === lineKey)?.label).toBe("My Line");
    });
  });

  it("resets a line label override to the channel name", async () => {
    const { key, lineKey, ch, result } = await renderLinesTab();
    const input = await screen.findByDisplayValue(ch.name);
    expect(queryIconButton(result.container, "sync")).toBeNull();
    fireEvent.change(input, { target: { value: "My Line" } });
    fireEvent.click(await findIconButton(result.container, "sync"));
    expect(await screen.findByDisplayValue(ch.name)).toBeDefined();
    expect(queryIconButton(result.container, "sync")).toBeNull();
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.lines.find((l) => l.key === lineKey)?.label).toBeUndefined();
    });
  });

  it("persists an aggregation change to the server", async () => {
    const { key, lineKey } = await renderLinesTab();
    fireEvent.click(await findDialogTriggerByText("Min/max"));
    fireEvent.click(await screen.findByText("Average"));
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.lines.find((l) => l.key === lineKey)?.aggregation).toBe("average");
    });
  });

  it("shows each sampling setting with its icon and a name that says what it sets", async () => {
    await renderLinesTab();
    const aggregation = await findDialogTriggerByText("Min/max");
    expect(queryIcon(aggregation, "waveform")).toBe(aggregation.firstElementChild);
    const detail = await findDialogTriggerByText("Medium detail");
    expect(queryIcon(detail, "meter-medium")).toBe(detail.firstElementChild);
  });

  it("describes each aggregation where it is chosen, with no search", async () => {
    await renderLinesTab();
    fireEvent.click(await findDialogTriggerByText("Min/max"));
    expect(await screen.findByText("Keeps spikes visible.")).toBeDefined();
    expect(screen.getByText("Smooths out noise.")).toBeDefined();
    expect(screen.queryByPlaceholderText(/Search/)).toBeNull();
  });

  it("persists a stroke width change to the server", async () => {
    const { key, lineKey } = await renderLinesTab();
    await screen.findByText("Min/max");
    const input = screen.getByDisplayValue("2");
    fireEvent.change(input, { target: { value: "5" } });
    fireEvent.blur(input);
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.lines.find((l) => l.key === lineKey)?.strokeWidth).toBe(5);
    });
  });

  it("rounds a stroke width drag to a whole number of pixels", async () => {
    const { key, lineKey } = await renderLinesTab();
    await screen.findByText("Min/max");
    const input = screen.getByDisplayValue("2");
    // Past the 15 px threshold, the width changes by a tenth of each pixel.
    const { release } = dragHandle(input, 15 + 7);
    await waitFor(() => expect(input).toHaveProperty("value", "3"));
    release();
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.lines.find((l) => l.key === lineKey)?.strokeWidth).toBe(3);
    });
  });

  it.each([
    ["float", DataType.FLOAT32],
    ["timestamp", DataType.TIMESTAMP],
  ])(
    "hides the aggregation for a line against a %s data channel",
    async (_, dataType) => {
      const x = await client.channels.create({ name: uniqueName("plot_x"), dataType });
      await renderLinesTab(x);
      await screen.findByText("Medium detail");
      await waitFor(() => expect(screen.queryByText("Min/max")).toBeNull());
    },
  );

  it("persists a series color picked from a palette as a named color", async () => {
    const series = (
      await client.colors.retrieve({ groups: [color.SERIES_PALETTE] })
    ).sort(color.compare);
    const { key, lineKey, result } = await renderLinesTab();
    await screen.findByText("Min/max");
    await pickNamedColor(result.container, series[2].name);
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.lines.find((l) => l.key === lineKey)?.color).toEqual({
        type: "named",
        key: series[2].key,
      });
    });
  });

  it("lists no color of another project", async () => {
    const other = await client.projects.create({ name: uniqueName("project") });
    const [shared, foreign] = await client.colors.create([
      { name: uniqueName("color"), light: "#00FF00" },
      { name: uniqueName("color"), light: "#0000FF", project: other.key },
    ]);
    const { result } = await renderLinesTab();
    await screen.findByText("Min/max");
    fireEvent.click(getBySelector(result.container, ".lyra-color-swatch"));
    expect(await screen.findByRole("button", { name: shared.name })).toBeDefined();
    expect(screen.queryByRole("button", { name: foreign.name })).toBeNull();
  });

  it("persists a detail change to the server", async () => {
    const { key, lineKey } = await renderLinesTab();
    fireEvent.click(await findDialogTriggerByText("Medium detail"));
    fireEvent.click(await screen.findByText("High"));
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.lines.find((l) => l.key === lineKey)?.detail).toBe("high");
    });
  });
});
