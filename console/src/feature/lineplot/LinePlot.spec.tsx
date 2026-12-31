// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, lineplot } from "@synnaxlabs/client";
import { canvas } from "@synnaxlabs/pluto/ether";
import { TimeRange, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { LinePlot } from "@/feature/lineplot";
import {
  client,
  ContentInPointer,
  createPreloadedState,
  createStubRegistry,
  dragSelect,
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

  describe("selection", () => {
    it("should store the time range of the box at the end of a select drag", async () => {
      const { key, result, store } = await renderLinePlot(ContentInPointer, {
        additionalRegistry: createStubRegistry({
          x1Bounds: { lower: 1_000_000_000, upper: 2_000_000_000 },
        }),
      });
      const timeRange = () =>
        documentIn(store.getState()[Session.LinePlot.SLICE_NAME], key)?.selection
          .timeRange;
      dragSelect(result.container, { x: 20, y: 20 }, { x: 80, y: 80 });
      await waitFor(() =>
        expect(timeRange()).toEqual({
          start: 1_000_000_000,
          end: 2_000_000_000,
        }),
      );
    });

    describe("while the store of the drag waits", () => {
      const AT_RELEASE = { lower: 1_000_000_000, upper: 2_000_000_000 };
      let x1Bounds = AT_RELEASE;

      const renderAndDrag = async () => {
        x1Bounds = AT_RELEASE;
        const { key, result, store } = await renderLinePlot(ContentInPointer, {
          additionalRegistry: createStubRegistry({ x1Bounds: () => x1Bounds }),
        });
        vi.useFakeTimers({
          toFake: [
            "setTimeout",
            "clearTimeout",
            "requestAnimationFrame",
            "cancelAnimationFrame",
          ],
        });
        dragSelect(result.container, { x: 20, y: 20 }, { x: 80, y: 80 });
        const selection = () =>
          documentIn(store.getState()[Session.LinePlot.SLICE_NAME], key)?.selection;
        return { result, selection };
      };

      const runTimers = async () =>
        await act(async () => {
          await vi.runOnlyPendingTimersAsync();
        });

      afterEach(() => {
        vi.useRealTimers();
      });

      it("should keep the time range of the release when the data moves", async () => {
        const { selection } = await renderAndDrag();
        await act(async () => {
          await vi.advanceTimersByTimeAsync(0);
        });
        expect(selection()?.timeRange ?? null).toBeNull();
        x1Bounds = { lower: 6_000_000_000, upper: 7_000_000_000 };
        await runTimers();
        expect(selection()?.timeRange).toEqual({
          start: AT_RELEASE.lower,
          end: AT_RELEASE.upper,
        });
      });

      it("should store no time range when the plot closes first", async () => {
        const { result, selection } = await renderAndDrag();
        result.unmount();
        await runTimers();
        expect(selection()?.timeRange ?? null).toBeNull();
      });
    });
  });
});
