// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, lineplot } from "@synnaxlabs/client";
import { mockBoundingClientRect } from "@synnaxlabs/lyra/testutil";
import { canvas, type lineplot as pLineplot } from "@synnaxlabs/pluto/ether";
import { box, type xy } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { afterAll, beforeAll, describe, expect, it } from "vitest";

import { LinePlot } from "@/feature/lineplot";
import {
  client,
  ContentInPointer,
  createPreloadedState,
  createStubRegistry,
  dragSelect,
  openPlotMenu,
  openRangeStripMenu,
  renderLinePlot,
  STUB_REGISTRY,
  type WorkerAnswers,
} from "@/feature/lineplot/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { getBySelector, installMissingGPU } from "@/testutil";

const { Content } = LinePlot.TABS[lineplot.TYPE_RESOURCE_ID.type];

await Content.preload();

describe("LinePlot tab content", () => {
  describe("when the canvas has no GPU", () => {
    installMissingGPU();

    it("shows a placeholder in place of the plot", async () => {
      const InCanvas = () => (
        <Vis.Canvas>
          <Content />
        </Vis.Canvas>
      );
      await renderLinePlot(InCanvas, { additionalRegistry: canvas.REGISTRY });
      expect(await screen.findByText("GPU required")).toBeDefined();
      expect(
        screen.getByText(
          "Line plots need a GPU to render. Run the Console on a machine with a GPU.",
        ),
      ).toBeDefined();
    });
  });

  it("should keep both views of a plot open when a line changes", async () => {
    const TwoViews = () => {
      const [open, setOpen] = useState(false);
      return (
        <>
          <ContentInPointer />
          {open && <ContentInPointer />}
          <button onClick={() => setOpen(true)}>Open second view</button>
        </>
      );
    };
    const [data] = await client.channels.create([
      { name: uniqueName("lp_views_data"), dataType: DataType.FLOAT64 },
    ]);
    const range = await createTestRange(client);
    const { key } = await renderLinePlot(TwoViews, {
      linePlot: {
        channels: { y1: [data.key] },
        ranges: [{ variant: "key", key: range.key }],
      },
      additionalRegistry: STUB_REGISTRY,
      preloadedState: (key) => createPreloadedState(key),
    });
    await screen.findByText(data.name);
    fireEvent.click(screen.getByText("Open second view"));
    await waitFor(() => expect(screen.getAllByText(data.name)).toHaveLength(2));
    const { lines } = await client.linePlots.retrieve({ key });
    const label = uniqueName("Thrust");
    await client.linePlots.dispatch(
      key,
      lineplot.setLineLabel({ key: lines[0].key, label }),
    );
    await waitFor(() => expect(screen.getAllByText(label)).toHaveLength(2));
  });

  describe("keys", () => {
    const press = (code: string, key: string) => {
      fireEvent.keyDown(document.body, { code, key });
      fireEvent.keyUp(document.body, { code, key });
    };
    const pressH = () => press("KeyH", "h");

    it("should pause and resume live plotting on H", async () => {
      const { key, store } = await renderLinePlot(ContentInPointer, {
        additionalRegistry: STUB_REGISTRY,
      });
      const hold = () =>
        documentIn(store.getState()[Session.LinePlot.SLICE_NAME], key)?.control.hold;
      pressH();
      await waitFor(() => expect(hold()).toBe(true));
      pressH();
      await waitFor(() => expect(hold()).toBe(false));
    });

    it("should pick the measure point on 1 and 2 while measure is on", async () => {
      const { key, store } = await renderLinePlot(ContentInPointer, {
        additionalRegistry: STUB_REGISTRY,
        preloadedState: (key) =>
          createPreloadedState(key, {
            control: { ...Session.LinePlot.ZERO_STATE.control, clickMode: "measure" },
          }),
      });
      const mode = () =>
        documentIn(store.getState()[Session.LinePlot.SLICE_NAME], key)?.measure.mode;
      press("Digit2", "2");
      await waitFor(() => expect(mode()).toBe("two"));
      press("Digit1", "1");
      await waitFor(() => expect(mode()).toBe("one"));
    });

    it("should leave the measure point alone while measure is off", async () => {
      const { key, store } = await renderLinePlot(ContentInPointer, {
        additionalRegistry: STUB_REGISTRY,
        preloadedState: (key) => createPreloadedState(key),
      });
      const mode = () =>
        documentIn(store.getState()[Session.LinePlot.SLICE_NAME], key)?.measure.mode;
      press("Digit2", "2");
      await expect.poll(mode).toBe("one");
    });
  });

  describe("selection menu", () => {
    const CREATE_RANGE = "Create range from selection";
    const INSIDE = { x: 50, y: 50 };
    const OUTSIDE = { x: 90, y: 90 };
    const pointer = ({ x, y }: xy.XY) => ({
      pointerId: 1,
      isPrimary: true,
      button: 0,
      clientX: x,
      clientY: y,
    });

    // jsdom has no Popover API, which the menu uses to show itself. The menu hides
    // itself on unmount, after each spec, so the stubs stay until the suite ends.
    beforeAll(() => {
      HTMLElement.prototype.showPopover = () => {};
      HTMLElement.prototype.hidePopover = () => {};
    });

    afterAll(() => {
      Reflect.deleteProperty(HTMLElement.prototype, "showPopover");
      Reflect.deleteProperty(HTMLElement.prototype, "hidePopover");
    });

    // select renders a plot and drags a selection from 20 to 80 on a 100 pixel canvas.
    const select = async (answers: WorkerAnswers = {}) => {
      const { key, result, store } = await renderLinePlot(ContentInPointer, {
        additionalRegistry: createStubRegistry(answers),
      });
      const viewport = getBySelector(result.container, ".pluto-line-plot__viewport");
      viewport.getBoundingClientRect = mockBoundingClientRect(0, 0, 100, 100);
      const state = () =>
        documentIn(store.getState()[Session.LinePlot.SLICE_NAME], key);
      const selected = () => !box.areaIsZero(state()?.selection.box ?? box.ZERO);
      dragSelect(result.container, { x: 20, y: 20 }, { x: 80, y: 80 });
      await waitFor(() => expect(selected()).toBe(true));
      const click = (at: xy.XY) => {
        fireEvent.pointerDown(viewport, pointer(at));
        fireEvent.pointerUp(viewport, pointer(at));
      };
      return { state, selected, click };
    };

    const expectNoSelectionItems = () => {
      expect(screen.getByText("Reload Console")).toBeDefined();
      expect(screen.queryByText(CREATE_RANGE)).toBeNull();
    };

    // A worker that is busy with a heavy plot answers long after the menu opens.
    const never = async () => await new Promise<never>(() => {});

    const CHANGE: pLineplot.BreaksChange = {
      openBreaks: [5],
      viewport: box.DECIMAL,
      held: [],
      selection: box.construct({ x: 0.2, y: 0.2 }, { x: 0.8, y: 0.8 }),
    };

    it("should offer the selection on a right click inside it", async () => {
      await select();
      openPlotMenu(INSIDE);
      expect(screen.getByText(CREATE_RANGE)).toBeDefined();
    });

    it("should clear the selection on a right click outside it", async () => {
      const { selected } = await select();
      openPlotMenu(OUTSIDE);
      expectNoSelectionItems();
      await waitFor(() => expect(selected()).toBe(false));
    });

    it("should clear the selection on a right click outside the plot area", async () => {
      const { selected } = await select();
      openPlotMenu({ x: 50, y: 110 });
      expectNoSelectionItems();
      await waitFor(() => expect(selected()).toBe(false));
    });

    it("should keep the selection on a right click on the range strip", async () => {
      await select();
      openRangeStripMenu();
      openPlotMenu(INSIDE);
      expect(screen.getByText(CREATE_RANGE)).toBeDefined();
    });

    it("should not offer the selection after a right click outside it while the worker is busy", async () => {
      await select({ getPersistedView: never });
      openPlotMenu(OUTSIDE);
      expectNoSelectionItems();
    });

    it("should not offer the selection after a click while the worker is busy", async () => {
      const { click } = await select({ getPersistedView: never });
      click(INSIDE);
      openPlotMenu(INSIDE);
      expectNoSelectionItems();
    });

    it("should not offer the selection while a click waits for the pick of a break", async () => {
      const { click } = await select({ breakChange: CHANGE, pick: never });
      click(INSIDE);
      openPlotMenu(INSIDE);
      expectNoSelectionItems();
    });

    it("should still offer the selection after a click that opens a break", async () => {
      const { click, state } = await select({
        breakChange: CHANGE,
        pick: () => ({ variant: "break", lower: 5 }),
      });
      click(INSIDE);
      await waitFor(() => expect(state()?.breaks.open).toEqual([5]));
      openPlotMenu(INSIDE);
      expect(screen.getByText(CREATE_RANGE)).toBeDefined();
    });
  });
});
