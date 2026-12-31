// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color as namedColor, DataType, lineplot } from "@synnaxlabs/client";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { lineplot as pLineplot } from "@synnaxlabs/pluto/ether";
import { bounds, box, color, TimeRange, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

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
  type WorkerAnswers,
} from "@/feature/lineplot/testutil";
import { findDownloadDialog } from "@/platform/framer/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { getBySelector } from "@/testutil";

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

describe("LinePlot legend", () => {
  it("should set the color of a line and not of its range with one range", async () => {
    const data = await createDataChannel();
    const range = await client.ranges.create({
      name: uniqueName("lp_legend_range"),
      timeRange: TIME_RANGE,
    });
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
    const ranges = await client.ranges.create(
      Array.from({ length: count }, () => ({
        name: uniqueName("lp_legend_range"),
        timeRange: TIME_RANGE,
      })),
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
});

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
    await findDownloadDialog();
    fireEvent.click(await screen.findByText("Show selected"));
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
    const dialog = await findDownloadDialog();
    expect(
      await within(dialog).findByRole("button", { name: `Range ${range.name}` }),
    ).toBeDefined();
    fireEvent.click(await screen.findByText("Show selected"));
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

describe("LinePlot view", () => {
  const POSITION: pLineplot.PersistedView = {
    variant: "position",
    x: { lower: 0.5, upper: 1 },
    y: bounds.DECIMAL,
  };
  const HELD: pLineplot.PersistedView = {
    variant: "time",
    timeRange: { start: 100, end: 200 },
    y: { y1: { lower: -5, upper: 5, lines: ["l1"] } },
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
