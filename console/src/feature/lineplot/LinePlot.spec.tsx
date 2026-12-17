// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot } from "@synnaxlabs/client";
import { Canvas } from "@synnaxlabs/pluto";
import { canvas } from "@synnaxlabs/pluto/ether";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { box } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { LinePlot } from "@/feature/lineplot";
import {
  createPreloadedState,
  openPlotContextMenu,
  renderLinePlot,
  STUB_REGISTRY,
} from "@/feature/lineplot/testutil";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { installMissingGPU } from "@/testutil";

const { Content } = LinePlot.TABS[lineplot.TYPE_RESOURCE_ID.type];

await Content.preload();

// A plot reads the pointer of its canvas, and these specs have no canvas.
const body = { current: document.body };
const InPointer = () => (
  <Canvas.Pointer container={body}>
    <Content />
  </Canvas.Pointer>
);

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

  describe("keys", () => {
    const press = (code: string, key: string) => {
      fireEvent.keyDown(document.body, { code, key });
      fireEvent.keyUp(document.body, { code, key });
    };
    const pressH = () => press("KeyH", "h");

    it("should pause and resume live plotting on H", async () => {
      const { key, store } = await renderLinePlot(InPointer, {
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
      const { key, store } = await renderLinePlot(InPointer, {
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
      const { key, store } = await renderLinePlot(InPointer, {
        additionalRegistry: STUB_REGISTRY,
        preloadedState: (key) => createPreloadedState(key),
      });
      const mode = () =>
        documentIn(store.getState()[Session.LinePlot.SLICE_NAME], key)?.measure.mode;
      press("Digit2", "2");
      await expect.poll(mode).toBe("one");
    });
  });

  describe("selection", () => {
    // On a rolling plot the data moves under the box, so the time range at the end of
    // the drag is the one the user selected.
    it("should copy the time range stored at the end of the drag", async () => {
      const writeText = stubClipboardWriteText();
      const timeRange = { start: 1_000_000_000, end: 2_000_000_000 };
      const { result } = await renderLinePlot(InPointer, {
        additionalRegistry: STUB_REGISTRY,
        preloadedState: (key) =>
          createPreloadedState(key, {
            selection: { box: box.construct(0.1, 0, 0.2, 1), timeRange },
          }),
      });
      openPlotContextMenu(result.container);
      fireEvent.click(await screen.findByText("Copy TypeScript time range"));
      await waitFor(() =>
        expect(writeText).toHaveBeenCalledWith("new TimeRange(1000000000, 2000000000)"),
      );
    });
  });
});
