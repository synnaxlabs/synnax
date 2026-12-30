// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, lineplot } from "@synnaxlabs/client";
import { mockBoundingClientRect } from "@synnaxlabs/lyra/testutil";
import { canvas } from "@synnaxlabs/pluto/ether";
import { box, TimeRange, TimeStamp, type xy } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";

import { LinePlot } from "@/feature/lineplot";
import {
  client,
  ContentInPointer,
  createPreloadedState,
  createStubRegistry,
  renderLinePlot,
  STUB_REGISTRY,
} from "@/feature/lineplot/testutil";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { installMissingGPU } from "@/testutil";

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
    const range = await client.ranges.create({
      name: uniqueName("lp_views_range"),
      timeRange: new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(5)),
    });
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
    const pointer = ({ x, y }: xy.XY, button: number) => ({
      pointerId: 1,
      isPrimary: true,
      button,
      clientX: x,
      clientY: y,
      altKey: true,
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

    afterEach(() => {
      vi.useRealTimers();
    });

    // select renders a plot and drags a selection from 20 to 80 on a 100 pixel canvas.
    const select = async (additionalRegistry = STUB_REGISTRY) => {
      const { key, store } = await renderLinePlot(ContentInPointer, {
        additionalRegistry,
      });
      const viewport = document.querySelector<HTMLElement>(
        ".pluto-line-plot__viewport",
      );
      if (viewport == null) throw new Error("no viewport rendered");
      viewport.getBoundingClientRect = mockBoundingClientRect(0, 0, 100, 100);
      vi.useFakeTimers({ toFake: ["requestAnimationFrame", "cancelAnimationFrame"] });
      fireEvent.pointerDown(viewport, pointer({ x: 20, y: 20 }, 0));
      fireEvent.pointerMove(viewport, pointer({ x: 80, y: 80 }, -1));
      act(() => {
        vi.advanceTimersToNextFrame();
      });
      fireEvent.pointerUp(viewport, pointer({ x: 80, y: 80 }, 0));
      vi.useRealTimers();
      const selection = () =>
        documentIn(store.getState()[Session.LinePlot.SLICE_NAME], key)?.selection.box;
      await waitFor(() => expect(box.areaIsZero(selection() ?? box.ZERO)).toBe(false));
      const openMenu = (at: xy.XY, target: Element = viewport) =>
        fireEvent.contextMenu(target, { button: 2, clientX: at.x, clientY: at.y });
      const click = () => {
        fireEvent.pointerDown(viewport, pointer(OUTSIDE, 0));
        fireEvent.pointerUp(viewport, pointer(OUTSIDE, 0));
      };
      return { openMenu, selection, click };
    };
    // A worker that is busy with a heavy plot answers long after the menu opens.
    const lateWorker = () =>
      createStubRegistry({ getPersistedView: async () => await new Promise(() => {}) });

    it("should offer the selection on a right click inside it", async () => {
      const { openMenu } = await select();
      openMenu(INSIDE);
      expect(screen.getByText(CREATE_RANGE)).toBeDefined();
    });

    it("should clear the selection on a right click outside it", async () => {
      const { openMenu, selection } = await select();
      openMenu(OUTSIDE);
      expect(screen.getByText("Reload Console")).toBeDefined();
      expect(screen.queryByText(CREATE_RANGE)).toBeNull();
      expect(box.areaIsZero(selection() ?? box.ZERO)).toBe(true);
    });

    it("should clear the selection before a late worker answers a right click", async () => {
      const { openMenu, selection } = await select(lateWorker());
      openMenu(OUTSIDE);
      expect(screen.getByText("Reload Console")).toBeDefined();
      expect(screen.queryByText(CREATE_RANGE)).toBeNull();
      expect(box.areaIsZero(selection() ?? box.ZERO)).toBe(true);
    });

    it("should clear the selection before a late worker answers a click", async () => {
      const { openMenu, selection, click } = await select(lateWorker());
      click();
      expect(box.areaIsZero(selection() ?? box.ZERO)).toBe(true);
      openMenu(OUTSIDE);
      expect(screen.getByText("Reload Console")).toBeDefined();
      expect(screen.queryByText(CREATE_RANGE)).toBeNull();
    });

    it("should clear the selection on a right click outside the plot area", async () => {
      const { openMenu, selection } = await select();
      const frame = document.querySelector(".pluto-line-plot");
      if (frame == null) throw new Error("no plot rendered");
      openMenu({ x: 50, y: 110 }, frame);
      expect(screen.getByText("Reload Console")).toBeDefined();
      expect(screen.queryByText(CREATE_RANGE)).toBeNull();
      expect(box.areaIsZero(selection() ?? box.ZERO)).toBe(true);
    });
  });
});
