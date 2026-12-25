// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot as lineplotClient } from "@synnaxlabs/client";
import { createTestClient, newStoredChannel } from "@synnaxlabs/client/testutil";
import {
  box,
  color,
  location,
  staticWindow,
  type sticky,
  TimeSpan,
  TimeStamp,
  uuid,
  xy,
} from "@synnaxlabs/x";
import { act, fireEvent, render, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { assert, beforeEach, describe, expect, it } from "vitest";

import { Aether } from "@/aether";
import { aether } from "@/aether/aether";
import { LinePlot } from "@/lineplot";
import { lineplot } from "@/lineplot/aether";
import { range } from "@/lineplot/range/aether";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";
import { line } from "@/vis/line/aether";
import { lineTest } from "@/vis/line/aether/testutil";
import { canvasTest } from "@/vis/render/testutil";

const client = createTestClient();

const LINE: Omit<lineplotClient.Line, "yChannel"> = {
  key: "line",
  yAxis: "y1",
  color: { type: "fixed", value: color.construct("#00aaff") },
  strokeWidth: 2,
  aggregation: "min_max",
  detail: "medium",
};

const RANGES: LinePlot.RangeSpec[] = [
  {
    key: "live",
    window: staticWindow(TimeStamp.seconds(1).spanRange(TimeSpan.SECOND)),
  },
];

// GLHost supplies the line GL program, as the canvas does in production.
const GLHost = ({ children }: PropsWithChildren): ReactElement => {
  const [{ path }] = Aether.use({
    type: lineTest.Host.TYPE,
    schema: lineTest.Host.stateZ,
    initialState: {},
  });
  return <Aether.Composite path={path}>{children}</Aether.Composite>;
};

// createGLRecorder returns a recorder whose GL context records the draws of lines.
const createGLRecorder = (): canvasTest.Recorder => {
  const recorder = canvasTest.record();
  (recorder as { gl: unknown }).gl = canvasTest.createGL().gl;
  return recorder;
};

const px = (x: number, y: number): sticky.XY => ({
  x,
  y,
  root: location.TOP_LEFT,
  units: { x: "px", y: "px" },
});

// all lists c and every component under it.
const all = (c: aether.Component): aether.Component[] => [
  c,
  ...(c instanceof aether.Composite ? c.children.flatMap(all) : []),
];

describe("LinePlot legend", () => {
  let wrapper: FC<PropsWithChildren>;
  let roots: aether.Root[];
  beforeEach(async () => {
    roots = [];
    wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: {
        ...lineplot.REGISTRY,
        ...range.REGISTRY,
        ...line.REGISTRY,
        [lineTest.Host.TYPE]: lineTest.Host,
      },
      renderContext: createGLRecorder(),
      telemFactories: [],
      onRoot: (r) => roots.push(r),
    });
  });

  const mount = async (position?: sticky.XY, lineCount = 1) => {
    const project = await client.projects.create({ name: `lineplot_${uuid.create()}` });
    const { key } = await client.lineplots.create({
      project: project.key,
      name: "plot",
    });
    await renderHookSuspended(() => LinePlot.use({ key }), { wrapper });
    const { result: dispatch } = renderHook(() => LinePlot.useDispatch(), { wrapper });
    const { key: yChannel } = await newStoredChannel(client);
    const actions: lineplotClient.Action[] = Array.from({ length: lineCount }, (_, i) =>
      lineplotClient.setLine({ line: { ...LINE, key: `line-${i}`, yChannel } }),
    );
    if (position != null) actions.push(lineplotClient.setLegendPosition({ position }));
    await act(async () => {
      await dispatch.current.dispatchAsync({ key, actions });
    });
    const { container } = render(
      <GLHost>
        <LinePlot.Scope.Provider value={key}>
          <LinePlot.LinePlot ranges={RANGES} style={{ width: 800, height: 400 }} />
        </LinePlot.Scope.Provider>
      </GLHost>,
      { wrapper },
    );
    return await waitFor(() => {
      const frame = container.querySelector(".pluto-line-plot");
      const viewport = container.querySelector(".pluto-line-plot__viewport");
      const legend = container.querySelector(".pluto-legend");
      const found = roots.flatMap(all);
      const plot = found.find((c) => c instanceof lineplot.LinePlot);
      const axis = found.find((c) => c instanceof lineplot.YAxis);
      const xAxis = found.find((c) => c instanceof lineplot.XAxis);
      assert(frame != null && viewport != null && legend != null);
      assert(plot != null && axis != null && xAxis != null);
      const left = (el: Element): number => el.getBoundingClientRect().left;
      return {
        // Gives the ticks of the left and bottom axes a size, as the plot does.
        sizeAxis: async (size: number) => {
          const track = { order: 1, size, ticks: size, label: 0 };
          act(() =>
            plot.setState((p) => ({
              ...p,
              tracks: {
                [axis.trackKey]: { ...track, key: axis.trackKey, loc: "left" },
                [xAxis.trackKey]: { ...track, key: xAxis.trackKey, loc: "bottom" },
              },
            })),
          );
          await waitFor(() => expect(left(viewport) - left(frame)).toBe(size));
        },
        fromPlot: () => left(legend) - left(viewport),
        fromFrame: () => left(legend) - left(frame),
        height: () => legend.getBoundingClientRect().height,
        drag: (by: xy.XY) => {
          const start = xy.translate(box.topLeft(legend), { x: 4, y: 3 });
          const at = ({ x, y }: xy.XY) => ({ pointerId: 1, clientX: x, clientY: y });
          const end = xy.translate(start, by);
          fireEvent.pointerDown(legend, { ...at(start), button: 0, isPrimary: true });
          fireEvent.pointerMove(window, at(end));
          fireEvent.pointerUp(window, at(end));
        },
      };
    });
  };

  it("should start inside the plot area as the axis grows", async () => {
    const { sizeAxis, fromPlot } = await mount();
    await sizeAxis(40);
    expect(fromPlot()).toBe(12);
    await sizeAxis(140);
    expect(fromPlot()).toBe(12);
  });

  it("should keep the place in the frame that a user chose", async () => {
    const { sizeAxis, fromFrame } = await mount(px(30, 50));
    await sizeAxis(40);
    expect(fromFrame()).toBe(30);
    await sizeAxis(140);
    expect(fromFrame()).toBe(30);
  });

  it("should stay where a drag to the default position ends", async () => {
    const { sizeAxis, fromFrame, drag } = await mount(px(70, 60));
    await sizeAxis(140);
    drag({ x: -20, y: -10 });
    await waitFor(() => expect(fromFrame()).not.toBe(70));
    expect(fromFrame()).toBeCloseTo(50, 1);
  });

  it("should cap the height at half of the frame before and after a drag", async () => {
    const { sizeAxis, fromFrame, height, drag } = await mount(undefined, 20);
    await sizeAxis(100);
    expect(height()).toBe(200);
    drag({ x: 60, y: 0 });
    await waitFor(() => expect(fromFrame()).toBeGreaterThan(112));
    expect(height()).toBe(200);
  });
});
