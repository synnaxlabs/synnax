// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  color as namedColor,
  DataType,
  lineplot,
  type ranger,
} from "@synnaxlabs/client";
import { lineplot as pLineplot } from "@synnaxlabs/pluto/ether";
import {
  bounds,
  box,
  color,
  dynamicWindow,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { LinePlot } from "@/feature/lineplot";
import {
  client,
  ContentInPointer,
  createPreloadedState,
  createStubRegistry,
  openPlotMenu,
  openRangeStripMenu,
  pickNamedColor,
  renderLinePlot,
  STUB_REGISTRY,
  withChannelMenu,
  type WorkerAnswers,
} from "@/feature/lineplot/testutil";
import { findDownloadDialog } from "@/platform/framer/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { captureBrowserDownloads, getBySelector } from "@/testutil";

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

describe("LinePlot legend", () => {
  it("should set the color of a line and not of its range with one range", async () => {
    const data = await createDataChannel();
    const range = await createTestRange(client, { timeRange: TIME_RANGE });
    const { key } = await renderLinePlot(ContentInPointer, {
      linePlot: {
        channels: { y1: [data.key] },
        ranges: [{ variant: "key", key: range.key }],
        axes: { x1: { key: "x1", kind: { type: "time", mode: "relative" } } },
      },
      additionalRegistry: STUB_REGISTRY,
      preloadedState: (key) => createPreloadedState(key),
    });
    const before = await client.linePlots.retrieve({ key });
    await screen.findByText(range.name);
    await screen.findByText(data.name);
    fireEvent.click(getBySelector(document, ".pluto-legend .lyra-color-swatch"));
    // A new line takes a series color, so its picker opens on the library.
    fireEvent.click(await screen.findByText("Custom"));
    fireEvent.change(await screen.findByLabelText("Hex"), {
      target: { value: "00ff00" },
    });
    await waitFor(async () => {
      const { lines, ranges } = await client.linePlots.retrieve({ key });
      expect(lines.map((l) => l.color)).toEqual([
        { type: "fixed", value: color.construct("#00ff00") },
      ]);
      expect(ranges).toEqual(before.ranges);
    });
    fireEvent.click(screen.getByRole("button", { name: "Auto" }));
    await waitFor(async () => {
      const { lines } = await client.linePlots.retrieve({ key });
      expect(lines[0].color?.type).toBe("named");
    });
  });

  it.each([
    {
      name: "a line with one range",
      count: 1,
      stored: ({ lines }: lineplot.LinePlot) => lines[0].color,
    },
    {
      name: "a range with two ranges",
      count: 2,
      stored: ({ ranges }: lineplot.LinePlot) => ranges[0].color,
    },
  ])("should link $name to a library color", async ({ count, stored }) => {
    const data = await createDataChannel();
    const ranges = await Promise.all(
      Array.from(
        { length: count },
        async () => await createTestRange(client, { timeRange: TIME_RANGE }),
      ),
    );
    const named = await client.colors.create({
      name: uniqueName("lp_legend_color"),
      light: "#ff0000",
      dark: "#ff0000",
    });
    const { key } = await renderLinePlot(ContentInPointer, {
      linePlot: {
        channels: { y1: [data.key] },
        ranges: ranges.map(({ key }) => ({ variant: "key", key })),
        axes: { x1: { key: "x1", kind: { type: "time", mode: "relative" } } },
      },
      additionalRegistry: STUB_REGISTRY,
      preloadedState: (key) => createPreloadedState(key),
    });
    await screen.findByText(ranges[0].name);
    await screen.findAllByText(data.name);
    const legend = getBySelector<HTMLElement>(document, ".pluto-legend");
    await pickNamedColor(legend, named.name);
    await waitFor(async () =>
      expect(stored(await client.linePlots.retrieve({ key }))).toEqual({
        type: "named",
        key: named.key,
      }),
    );
    // The swatch follows a later edit of the library color.
    const green = color.construct("#00ff00");
    await client.colors.dispatch(named.key, [
      namedColor.set({ path: ["light"], value: green }),
      namedColor.set({ path: ["dark"], value: green }),
    ]);
    await waitFor(() =>
      expect(
        getBySelector<HTMLElement>(legend, ".lyra-color-swatch").style.getPropertyValue(
          "--pluto-swatch-color",
        ),
      ).toBe(color.hex(green)),
    );
  });

  it("should list the colors that the project of the plot can use", async () => {
    const data = await createDataChannel();
    const range = await client.ranges.create({
      name: uniqueName("lp_legend_range"),
      timeRange: TIME_RANGE,
    });
    const { key } = await renderLinePlot(ContentInPointer, {
      linePlot: {
        channels: { y1: [data.key] },
        ranges: [{ variant: "key", key: range.key }],
      },
      additionalRegistry: STUB_REGISTRY,
      preloadedState: (key) => createPreloadedState(key),
    });
    await screen.findAllByText(data.name);
    const { project } = await client.linePlots.retrieve(key);
    const other = await client.projects.create({ name: uniqueName("project") });
    const name = uniqueName("lp_legend_color");
    const [shared, own, foreign] = await client.colors.create([
      { name: `${name}_shared`, light: "#00ff00" },
      { name: `${name}_own`, light: "#ff0000", project },
      { name: `${name}_foreign`, light: "#0000ff", project: other.key },
    ]);
    fireEvent.click(getBySelector(document, ".pluto-legend .lyra-color-swatch"));
    expect(await screen.findByRole("button", { name: shared.name })).toBeTruthy();
    expect(await screen.findByRole("button", { name: own.name })).toBeTruthy();
    expect(screen.queryByRole("button", { name: foreign.name })).toBeNull();
  });
});

describe("LinePlot controls", () => {
  it("should wrap its buttons over the whole width of a narrow pane", async () => {
    const { result } = await renderLinePlot(ContentInPointer, {
      additionalRegistry: STUB_REGISTRY,
      preloadedState: (key) => createPreloadedState(key),
    });
    await screen.findByRole("button", { name: "Show tooltip on hover" });
    const buttons = () =>
      within(screen.getByRole("toolbar"))
        .getAllByRole("button")
        .map((b) => b.getBoundingClientRect());
    const lines = () => new Set(buttons().map(({ top }) => Math.round(top))).size;
    expect(lines()).toBe(1);
    const left = Math.min(...buttons().map((b) => b.left));
    const { right } = screen.getByRole("toolbar").getBoundingClientRect();
    const container = getBySelector<HTMLElement>(
      result.container,
      ".console-line-plot__container",
    );
    const { paddingLeft, paddingRight } = getComputedStyle(container);
    const padding = parseFloat(paddingLeft) + parseFloat(paddingRight);
    // One line fits exactly.
    container.style.width = `${Math.ceil(right - left + padding)}px`;
    expect(lines()).toBe(1);
    container.style.width = `${Math.ceil((right - left) / 2 + padding)}px`;
    expect(lines()).toBeGreaterThan(1);
    const pane = container.getBoundingClientRect();
    buttons().forEach((b) => {
      expect(b.left).toBeGreaterThanOrEqual(pane.left);
      expect(b.right).toBeLessThanOrEqual(pane.right);
    });
  });
});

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
    await findDownloadDialog();
    fireEvent.click(await screen.findByText("Show selected"));
    expect(await screen.findByText(data.name)).toBeDefined();
  });

  it("should download a range of the strip with its name and the plotted channels", async () => {
    const data = await createDataChannel();
    const range = await createTestRange(client, { timeRange: TIME_RANGE });
    await renderLinePlot(ContentInPointer, {
      linePlot: { channels: { y1: [data.key] } },
      additionalRegistry: createStubRegistry({
        hoveredRange: { ...range.payload, viewport: { lower: 0.25, upper: 0.75 } },
      }),
      preloadedState: (key) => createPreloadedState(key),
    });
    openRangeStripMenu();
    fireEvent.click(await screen.findByText("Download data"));
    const dialog = await findDownloadDialog();
    expect(
      await within(dialog).findByRole("button", { name: `Range ${range.name}` }),
    ).toBeDefined();
    fireEvent.click(await screen.findByText("Show selected"));
    expect(await screen.findByText(data.name)).toBeDefined();
    const downloads = captureBrowserDownloads();
    onTestFinished(() => void vi.restoreAllMocks());
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Download" }));
    });
    await waitFor(() =>
      expect(downloads.anchors[0]?.download).toBe(`${range.name}.csv`),
    );
  });

  it("should leave the default T0 of a range alone on a save with no edit", async () => {
    const data = await createDataChannel();
    const range = await createTestRange(client, { timeRange: TIME_RANGE });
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

describe("LinePlot legend menu", () => {
  const renderPlot = async (
    mode: "absolute" | "relative",
    ...ranges: ranger.Ref[]
  ): Promise<channel.Channel> => {
    const data = await createDataChannel();
    await renderLinePlot(withChannelMenu(ContentInPointer), {
      linePlot: {
        channels: { y1: [data.key] },
        ranges,
        axes: { x1: { key: "x1", kind: { type: "time", mode } } },
      },
      additionalRegistry: STUB_REGISTRY,
      preloadedState: (key) => createPreloadedState(key),
    });
    return data;
  };

  const TIME_WINDOW: ranger.Ref = {
    variant: "window",
    window: staticWindow(TIME_RANGE),
  };

  const openEntryMenu = async (name: string): Promise<HTMLElement> => {
    fireEvent.contextMenu(await screen.findByText(name));
    return await screen.findByRole("menu");
  };

  it("should open the channel menu on a channel in absolute time", async () => {
    const data = await renderPlot("absolute", TIME_WINDOW);
    const menu = await openEntryMenu(data.name);
    expect(within(menu).getByText(`Menu of channel ${data.key}`)).toBeDefined();
    expect(within(menu).queryByText("Isolate in this range")).toBeNull();
  });

  it("should put the items of the plot first on a channel in relative time", async () => {
    const data = await renderPlot("relative", TIME_WINDOW);
    const menu = await openEntryMenu(data.name);
    const items = within(menu)
      .getAllByRole("menuitem")
      .map((item) => item.textContent.trim());
    expect(items.slice(0, 4)).toEqual([
      "Isolate in this range",
      "Isolate in all ranges",
      "Hide in all ranges",
      `Menu of channel ${data.key}`,
    ]);
  });

  it("should download a channel on the time of the plot", async () => {
    const windowOf = (start: number, end: number): ranger.Ref => ({
      variant: "window",
      window: staticWindow(
        new TimeRange(
          new TimeStamp(new Date(2020, 7, 23, start)),
          new TimeStamp(new Date(2020, 7, 23, end)),
        ),
      ),
    });
    const data = await renderPlot("absolute", windowOf(9, 10), windowOf(11, 12));
    const menu = await openEntryMenu(data.name);
    fireEvent.click(await within(menu).findByText("Download data"));
    const dialog = await findDownloadDialog();
    expect(await within(dialog).findByText("2 times")).toBeDefined();
    expect(dialog.textContent).toMatch(
      /Aug 23, 2020 09:00:00.*Aug 23, 2020 .*12:00:00/,
    );
    expect(await within(dialog).findByText("1 selected")).toBeDefined();
  });

  it("should open the range menu on a saved range", async () => {
    const range = await client.ranges.create({
      name: uniqueName("lp_legend_menu"),
      timeRange: TIME_RANGE,
    });
    await renderPlot("relative", { variant: "key", key: range.key });
    const menu = await openEntryMenu(range.name);
    const texts = ["Isolate", "Zoom to range", "Set T0...", "Open", "Rename", "Labels"];
    for (const text of texts) expect(await within(menu).findByText(text)).toBeDefined();
    expect(within(menu).queryByText("Undo")).toBeNull();
  });

  it("should keep the items of the plot alone on a time window", async () => {
    await renderPlot("relative", TIME_WINDOW);
    const name = await waitFor(() =>
      getBySelector<HTMLElement>(document, ".pluto-legend-name__text"),
    );
    fireEvent.contextMenu(name);
    const menu = await screen.findByRole("menu");
    expect(await within(menu).findByText("Isolate")).toBeDefined();
    expect(within(menu).queryByText("Labels")).toBeNull();
    expect(within(menu).queryByText("Undo")).toBeNull();
  });

  it("should open the menu of the plot on a live window in relative time", async () => {
    await renderPlot("relative", TIME_WINDOW, {
      variant: "window",
      window: dynamicWindow(TimeSpan.minutes(5)),
    });
    const liveName = await waitFor(() => {
      const names = document.querySelectorAll(".pluto-legend-name__text");
      expect(names).toHaveLength(2);
      return names[1];
    });
    fireEvent.contextMenu(liveName);
    const menu = await screen.findByRole("menu");
    expect(await within(menu).findByText("Undo")).toBeDefined();
    expect(within(menu).queryByText("Isolate")).toBeNull();
  });

  it("should open the menu of the plot on a deleted channel in absolute time", async () => {
    const data = await renderPlot("absolute", TIME_WINDOW);
    await screen.findByText(data.name);
    const legend = getBySelector<HTMLElement>(document, ".pluto-legend");
    await client.channels.delete(data.key);
    fireEvent.contextMenu(await within(legend).findByText("Deleted channel"));
    expect(await screen.findByText("Undo")).toBeDefined();
    expect(screen.queryByText(`Menu of channel ${data.key}`)).toBeNull();
  });

  it("should open the menu of the plot off the legend", async () => {
    const data = await renderPlot("absolute", TIME_WINDOW);
    await screen.findByText(data.name);
    openPlotMenu();
    const menu = await screen.findByRole("menu");
    expect(await within(menu).findByText("Undo")).toBeDefined();
    expect(within(menu).queryByText(`Menu of channel ${data.key}`)).toBeNull();
  });
});

describe("LinePlot view", () => {
  const POSITION: pLineplot.PersistedView = {
    variant: "position",
    x: { lower: 0.5, upper: 1 },
    y: bounds.DECIMAL,
  };
  const HELD: pLineplot.PersistedView = {
    variant: "time",
    timeRange: { start: 100, end: 200 },
    y: { y1: { lower: -5, upper: 5, lines: ["l1"], units: "psi" } },
  };

  // render renders a plot with worker answers, and records each stored viewport.
  const render = async (answers: WorkerAnswers) => {
    const { key, result, store } = await renderLinePlot(ContentInPointer, {
      additionalRegistry: createStubRegistry(answers),
      preloadedState: (key) => createPreloadedState(key),
    });
    const state = () => documentIn(store.getState()[Session.LinePlot.SLICE_NAME], key);
    const stored = [state()?.viewport];
    store.subscribe(() => {
      const viewport = state()?.viewport;
      if (viewport !== stored.at(-1)) stored.push(viewport);
    });
    const mask = getBySelector(result.container, ".pluto-viewport-mask__container");
    const zoomIn = (): void => {
      const { x, y } = box.center(box.construct(mask));
      fireEvent.wheel(mask, { deltaY: -100, clientX: x, clientY: y });
    };
    return { key, store, state, stored: () => stored.slice(1), zoomIn };
  };

  it("should store the times of a view that stays", async () => {
    const { stored, zoomIn } = await render({ getPersistedView: () => HELD });
    zoomIn();
    await waitFor(() => expect(stored()).toEqual([{ renderTrigger: 0, view: HELD }]));
  });

  it("should store the position of a view that follows", async () => {
    const { stored, zoomIn } = await render({});
    zoomIn();
    await waitFor(() => expect(stored()).toHaveLength(1));
    const view = stored()[0]?.view;
    if (view?.variant !== "position") throw new Error("expected a position");
    expect(bounds.span(view.x)).toBeLessThan(1);
    expect(bounds.span(view.y)).toBeLessThan(1);
  });

  it("should drop the times of a zoom in a pause when the pause ends", async () => {
    const { key, store, state, stored, zoomIn } = await render({
      getPersistedView: (b) =>
        box.equals(b, box.DECIMAL) ? pLineplot.HOME_VIEW : HELD,
    });
    act(() => {
      store.dispatch(Session.LinePlot.setControlHold({ key, hold: true }));
    });
    zoomIn();
    await waitFor(() => expect(stored()).toEqual([{ renderTrigger: 0, view: HELD }]));
    act(() => {
      store.dispatch(Session.LinePlot.setControlHold({ key, hold: false }));
    });
    await waitFor(() =>
      expect(state()?.viewport).toEqual({
        renderTrigger: 0,
        view: pLineplot.HOME_VIEW,
      }),
    );
  });

  it("should store the view of a break change after that of the zoom before it", async () => {
    const viewport = box.construct(0.25, 0, 0.5, 1);
    const { state, stored, zoomIn } = await render({
      breakChange: { openBreaks: [5], viewport, held: [], selection: box.ZERO },
      getPersistedView: (b) => (box.equals(b, viewport) ? HELD : POSITION),
    });
    openPlotMenu();
    const open = await screen.findByText("Open all breaks");
    zoomIn();
    fireEvent.click(open);
    await waitFor(() => expect(state()?.breaks.open).toEqual([5]));
    expect(stored()).toEqual([
      { renderTrigger: 0, view: POSITION },
      { renderTrigger: 0, view: HELD },
    ]);
  });
});
