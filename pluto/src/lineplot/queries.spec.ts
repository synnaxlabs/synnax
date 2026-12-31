// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  color as colorClient,
  DataType,
  lineplot,
  NotFoundError,
  query,
  type text,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { color, id, uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { PropsWithChildren } from "react";
import { assert, beforeEach, describe, expect, it } from "vitest";

import { Color } from "@/color";
import { LinePlot } from "@/lineplot";
import {
  createAsyncSynnaxWrapper,
  expectMultiple,
  expectMultipleRename,
  expectRename,
  renderHookSuspended,
} from "@/testutil";

const client = createTestClient();

const TITLE_STYLE: text.Ref = { type: "fixed", size: 27, weight: 500 };

/** Returns the series colors in palette order. */
const retrieveSeries = async (): Promise<colorClient.Named[]> =>
  (await client.colors.retrieve({ groups: [colorClient.SERIES_PALETTE] })).sort(
    colorClient.compare,
  );

const createChannel = async () =>
  (
    await client.channels.create({
      name: `lp_${uuid.create().replace(/-/g, "_")}`,
      dataType: DataType.FLOAT32,
      virtual: true,
    })
  ).key;

/** Dispatches title edits, which no hook of the other state should re-render for. */
const changeTitle = async (
  dispatch: ReturnType<typeof LinePlot.useDispatch>,
  key: lineplot.Key,
): Promise<void> => {
  await act(async () => {
    await dispatch.dispatchAsync({
      key,
      actions: [
        lineplot.setTitleVisible({ visible: true }),
        lineplot.setTitleStyle({ textStyle: TITLE_STYLE }),
      ],
    });
  });
};

describe("lineplot queries", () => {
  let wrapper: React.FC<PropsWithChildren>;
  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  // A client that did not create the line plots holds none of them in its cache.
  const createColdWrapper = async () =>
    await createAsyncSynnaxWrapper({ client: createTestClient() });

  describe("use", () => {
    it("should retrieve a line plot by key", async () => {
      const project = await client.projects.create({
        name: `test_project ${id.create()}`,
      });
      const plot = await client.linePlots.create({
        project: project.key,
        name: "retrieve_test",
      });

      const { result } = await renderHookSuspended(
        () => LinePlot.use({ key: plot.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => {
        expect(result.current).not.toBeNull();
      });
      expect(result.current?.key).toEqual(plot.key);
      expect(result.current?.name).toEqual("retrieve_test");
    });

    it("should fetch a line plot that the cache does not hold", async () => {
      const project = await client.projects.create({
        name: `test_project ${id.create()}`,
      });
      const plot = await client.linePlots.create({
        project: project.key,
        name: "fetch_test",
      });
      const { result } = await renderHookSuspended(
        () => LinePlot.use({ key: plot.key }),
        { wrapper: await createColdWrapper() },
      );
      await waitFor(() => expect(result.current?.name).toEqual("fetch_test"));
    });

    it("should cache retrieved line plots", async () => {
      const project = await client.projects.create({
        name: `cache_project ${id.create()}`,
      });
      const plot = await client.linePlots.create({
        project: project.key,
        name: "cached_plot",
      });

      const { result: result1 } = await renderHookSuspended(
        () => LinePlot.use({ key: plot.key }),
        { wrapper },
      );
      await waitFor(() => expect(result1.current).not.toBeNull());

      const { result: result2 } = await renderHookSuspended(
        () => LinePlot.use({ key: plot.key }),
        { wrapper },
      );
      await waitFor(() => expect(result2.current).not.toBeNull());
      expect(result2.current).toEqual(result1.current);
    });
  });

  describe("useMultiple", () => {
    const createPlot = async () => {
      const project = await client.projects.create({
        name: `test_project ${id.create()}`,
      });
      return await client.linePlots.create({
        project: project.key,
        name: `plot_${uuid.create()}`,
      });
    };

    it("should retrieve the line plots with the keys", async () => {
      const [a, b] = await Promise.all([createPlot(), createPlot()]);
      await expectMultiple(LinePlot.useMultiple, [a.key, b.key], wrapper);
    });

    it("should fetch line plots that the cache does not hold", async () => {
      const [a, b] = await Promise.all([createPlot(), createPlot()]);
      const cold = await createColdWrapper();
      await expectMultiple(LinePlot.useMultiple, [a.key, b.key], cold);
    });

    it("should update when one of the line plots is renamed", async () => {
      const [a, b] = await Promise.all([createPlot(), createPlot()]);
      await expectMultipleRename(
        LinePlot.useMultiple,
        [a.key, b.key],
        async (key, name) => await client.linePlots.rename(key, name),
        wrapper,
      );
    });
  });

  describe("useCreate", () => {
    it("should create a new line plot", async () => {
      const project = await client.projects.create({
        name: `create_project ${id.create()}`,
      });

      const { result } = renderHook(() => LinePlot.useCreate(), { wrapper });

      const key = uuid.create();
      await act(async () => {
        await result.current.updateAsync({
          key,
          project: project.key,
          name: "created_plot",
        });
      });

      expect(result.current.variant).toEqual("success");
      expect(result.current.data?.name).toEqual("created_plot");
      expect(result.current.data?.project).toEqual(project.key);

      const retrieved = await client.linePlots.retrieve(key);
      expect(retrieved.name).toEqual("created_plot");
    });

    it("should number a taken name and cache the stored one", async () => {
      const { key: project } = await client.projects.create({
        name: `taken_project ${id.create()}`,
      });
      await client.linePlots.create({ name: "taken", project });
      const { result } = renderHook(() => LinePlot.useCreate(), { wrapper });
      const key = uuid.create();
      await act(async () => {
        await result.current.updateAsync({ key, name: "taken", project });
      });
      const cached = client.linePlots.watch(key).getCached();
      assert(query.isLive(cached));
      expect(cached.name).toEqual("taken (1)");
    });

    it("should store created line plot in flux store", async () => {
      const project = await client.projects.create({
        name: `store_project ${id.create()}`,
      });

      const { result: createResult } = renderHook(() => LinePlot.useCreate(), {
        wrapper,
      });

      const key = uuid.create();
      await act(async () => {
        await createResult.current.updateAsync({
          key,
          project: project.key,
          name: "stored_plot",
        });
      });

      const { result: retrieveResult } = await renderHookSuspended(
        () => LinePlot.use({ key }),
        { wrapper },
      );
      await waitFor(() => expect(retrieveResult.current).not.toBeNull());
      expect(retrieveResult.current?.name).toEqual("stored_plot");
    });
  });

  describe("useRename", () => {
    it("should rename a line plot", async () => {
      const project = await client.projects.create({
        name: `rename_project ${id.create()}`,
      });
      const plot = await client.linePlots.create({
        project: project.key,
        name: "original_name",
      });

      await expectRename(LinePlot, wrapper, plot.key, "original_name", "renamed_plot");
      const retrieved = await client.linePlots.retrieve(plot.key);
      expect(retrieved.name).toEqual("renamed_plot");
    });

    it("should update cached plot after rename", async () => {
      const project = await client.projects.create({
        name: `rename_cache_project ${id.create()}`,
      });
      const plot = await client.linePlots.create({
        project: project.key,
        name: "cache_original",
      });

      const { result } = await renderHookSuspended(
        () => ({
          retrieve: LinePlot.use({ key: plot.key }),
          rename: LinePlot.useRename(),
        }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.retrieve).not.toBeNull());

      await act(async () => {
        await result.current.rename.updateAsync({
          key: plot.key,
          name: "cache_renamed",
        });
      });

      await waitFor(() => {
        expect(result.current.retrieve?.name).toEqual("cache_renamed");
      });
    });
  });

  describe("useDelete", () => {
    it("should delete a single line plot", async () => {
      const project = await client.projects.create({
        name: `delete_project ${id.create()}`,
      });
      const plot = await client.linePlots.create({
        project: project.key,
        name: "delete_single",
      });

      const { result } = renderHook(() => LinePlot.useDelete(), { wrapper });

      await act(async () => {
        await result.current.updateAsync(plot.key);
      });
      expect(result.current.variant).toEqual("success");
      await expect(client.linePlots.retrieve(plot.key)).rejects.toThrow(NotFoundError);
    });

    it("should delete multiple line plots", async () => {
      const project = await client.projects.create({
        name: `delete_multi_project ${id.create()}`,
      });
      const plot1 = await client.linePlots.create({
        project: project.key,
        name: "delete_multi_1",
      });
      const plot2 = await client.linePlots.create({
        project: project.key,
        name: "delete_multi_2",
      });

      const { result } = renderHook(() => LinePlot.useDelete(), { wrapper });

      await act(async () => {
        await result.current.updateAsync([plot1.key, plot2.key]);
      });

      expect(result.current.variant).toEqual("success");

      await expect(client.linePlots.retrieve(plot1.key)).rejects.toThrow(NotFoundError);
      await expect(client.linePlots.retrieve(plot2.key)).rejects.toThrow(NotFoundError);
    });
  });

  describe("useDispatch", () => {
    const createPlot = async () => {
      const proj = await client.projects.create({
        name: `dispatch_ws_${uuid.create()}`,
      });
      return await client.linePlots.create({
        project: proj.key,
        name: "dispatch_test",
      });
    };

    const loadAndUse = async <T>(key: string, hook: () => T) => {
      const retrieve = await renderHookSuspended(() => LinePlot.use({ key }), {
        wrapper,
      });
      await waitFor(() => expect(retrieve.result.current).toBeDefined());
      return renderHook(hook, { wrapper });
    };

    it("applies a rename dispatch and updates the cached plot", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        retrieve: LinePlot.use({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.set({ path: ["name"], value: "after_dispatch" })],
        });
      });
      await waitFor(() =>
        expect(result.current.retrieve?.name).toEqual("after_dispatch"),
      );
    });

    it("restores prior axis bounds after undoing a setAxis dispatch", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        retrieve: LinePlot.use({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
        undo: LinePlot.useUndo({ key: created.key }),
      }));
      await waitFor(() => expect(result.current.retrieve?.axes.x1).toBeDefined());
      const original = result.current.retrieve.axes.x1;
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setAxisBounds({
              key: original.key,
              bounds: { lower: 0, upper: 100 },
              manualBounds: { lower: true, upper: true },
            }),
          ],
        });
      });
      await waitFor(() =>
        expect(result.current.retrieve?.axes.x1.bounds?.upper).toEqual(100),
      );
      await act(async () => result.current.undo.undo());
      await waitFor(() =>
        expect(result.current.retrieve?.axes.x1.bounds?.upper).toEqual(
          original.bounds?.upper,
        ),
      );
    });

    it("re-applies an axis change after undo then redo", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        retrieve: LinePlot.use({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
        undo: LinePlot.useUndo({ key: created.key }),
        redo: LinePlot.useRedo({ key: created.key }),
      }));
      await waitFor(() => expect(result.current.retrieve?.axes.x1).toBeDefined());
      const original = result.current.retrieve.axes.x1;
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setAxisBounds({
              key: original.key,
              bounds: { lower: -5, upper: 25 },
              manualBounds: { lower: true, upper: true },
            }),
          ],
        });
      });
      await waitFor(() =>
        expect(result.current.retrieve?.axes.x1.bounds?.upper).toEqual(25),
      );
      await act(async () => result.current.undo.undo());
      await waitFor(() =>
        expect(result.current.retrieve?.axes.x1.bounds?.upper).toEqual(
          original.bounds?.upper,
        ),
      );
      await act(async () => result.current.redo.redo());
      await waitFor(() =>
        expect(result.current.retrieve?.axes.x1.bounds?.upper).toEqual(25),
      );
    });

    it("coalesces a stream of setAxis on the same axis into a single undo step", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        retrieve: LinePlot.use({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
        undo: LinePlot.useUndo({ key: created.key }),
      }));
      await waitFor(() => expect(result.current.retrieve?.axes.x1).toBeDefined());
      const original = result.current.retrieve.axes.x1;
      // Sent at once: a wait for each round trip can outlast the coalesce window.
      await act(async () => {
        await Promise.all(
          [20, 30, 40].map((upper) =>
            result.current.dispatch.dispatchAsync({
              key: created.key,
              actions: [
                lineplot.setAxisBounds({
                  key: original.key,
                  bounds: { lower: 0, upper },
                  manualBounds: { lower: true, upper: true },
                }),
              ],
            }),
          ),
        );
      });
      await waitFor(() =>
        expect(result.current.retrieve?.axes.x1.bounds?.upper).toEqual(40),
      );
      await act(async () => result.current.undo.undo());
      await waitFor(() =>
        expect(result.current.retrieve?.axes.x1.bounds?.upper).toEqual(
          original.bounds?.upper,
        ),
      );
    });

    it("does not coalesce setAxis across different axes", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        retrieve: LinePlot.use({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
        undo: LinePlot.useUndo({ key: created.key }),
      }));
      await waitFor(() => expect(result.current.retrieve?.axes.x1).toBeDefined());
      const x1Orig = result.current.retrieve.axes.x1;
      const y1Orig = result.current.retrieve.axes.y1;
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setAxisBounds({
              key: x1Orig.key,
              bounds: { lower: 0, upper: 50 },
              manualBounds: { lower: true, upper: true },
            }),
          ],
        });
      });
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setAxisBounds({
              key: y1Orig.key,
              bounds: { lower: 0, upper: 70 },
              manualBounds: { lower: true, upper: true },
            }),
          ],
        });
      });
      await waitFor(() => {
        expect(result.current.retrieve?.axes.x1.bounds?.upper).toEqual(50);
        expect(result.current.retrieve?.axes.y1.bounds?.upper).toEqual(70);
      });
      // One undo reverts only the most recent gesture (y1).
      await act(async () => result.current.undo.undo());
      await waitFor(() => {
        expect(result.current.retrieve?.axes.x1.bounds?.upper).toEqual(50);
        expect(result.current.retrieve?.axes.y1.bounds?.upper).toEqual(
          y1Orig.bounds?.upper,
        );
      });
    });

    it("keeps setLine creates out of the undo stack so Cmd+Z never silently no-ops", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        retrieve: LinePlot.use({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
        undo: LinePlot.useUndo({ key: created.key }),
      }));
      // Establish a baseline undoable entry that undo MUST be able to revert.
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setTitleVisible({ visible: true }),
            lineplot.setTitleStyle({ textStyle: TITLE_STYLE }),
          ],
        });
      });
      await waitFor(() => expect(result.current.retrieve?.title.visible).toBe(true));
      // setLine create — should NOT push to the undo stack.
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setLine({
              line: {
                key: "line-new",
                yAxis: "y1",
                yChannel: 1,
                label: "ghost",
                color: { type: "fixed", value: color.construct("#ff0000") },
                strokeWidth: 2,
                aggregation: "min_max",
                detail: "medium",
              },
            }),
          ],
        });
      });
      await waitFor(() =>
        expect(
          result.current.retrieve?.lines.find((l) => l.key === "line-new"),
        ).toBeDefined(),
      );
      // Undo must revert the title change, NOT silently no-op the line create.
      await act(async () => result.current.undo.undo());
      await waitFor(() => expect(result.current.retrieve?.title.visible).toBe(false));
    });
  });

  describe("selectors", () => {
    const createPlot = async () => {
      const proj = await client.projects.create({
        name: `selector_ws_${uuid.create()}`,
      });
      return await client.linePlots.create({
        project: proj.key,
        name: "selector_test",
      });
    };

    const loadAndUse = async <T>(key: string, hook: () => T) => {
      const retrieve = await renderHookSuspended(() => LinePlot.use({ key }), {
        wrapper,
      });
      await waitFor(() => expect(retrieve.result.current).toBeDefined());
      return renderHook(hook, { wrapper });
    };

    it("useName returns the name and updates after a rename", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        name: LinePlot.useName({ key: created.key }),
        rename: LinePlot.useRename(),
      }));
      expect(result.current.name).toEqual("selector_test");
      await act(async () => {
        await result.current.rename.updateAsync({
          key: created.key,
          name: "selector_renamed",
        });
      });
      await waitFor(() => expect(result.current.name).toEqual("selector_renamed"));
    });

    it("useProject returns the project of the plot", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () =>
        LinePlot.useProject({ key: created.key }),
      );
      expect(result.current).toBe(created.project);
    });

    it("useTitle returns the title and updates after a setTitle dispatch", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        title: LinePlot.useTitle({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.title.visible).toBe(false);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setTitleVisible({ visible: true }),
            lineplot.setTitleStyle({ textStyle: TITLE_STYLE }),
          ],
        });
      });
      await waitFor(() => {
        expect(result.current.title.visible).toBe(true);
        expect(result.current.title.textStyle).toEqual(TITLE_STYLE);
      });
    });

    it("useLegend updates after a setLegend dispatch", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        legend: LinePlot.useLegend({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      const original = result.current.legend;
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.setLegendHidden({ hidden: !original.hidden })],
        });
      });
      await waitFor(() =>
        expect(result.current.legend.hidden).toEqual(!original.hidden),
      );
    });

    it("useRanges updates after addRange", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        ranges: LinePlot.useRanges({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.ranges).toEqual([]);
      const ref = { variant: "key" as const, key: uuid.create() };
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.addRange({ range: ref })],
        });
      });
      await waitFor(() =>
        expect(result.current.ranges).toEqual([expect.objectContaining(ref)]),
      );
    });

    it("useRangeColors resolves the stored and the auto color of each range", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        colors: LinePlot.useRangeColors({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      const red = color.construct("#ff0000");
      const refs = [
        {
          variant: "key" as const,
          key: uuid.create(),
          color: { type: "fixed" as const, value: red },
        },
        { variant: "key" as const, key: uuid.create() },
      ];
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: refs.map((range) => lineplot.addRange({ range })),
        });
      });
      const series = (await retrieveSeries()).map((c) => c.light);
      // The auto color resolves once the series colors load.
      await waitFor(() =>
        expect(series).toContainEqual(result.current.colors[1].color),
      );
      expect(result.current.colors[0]).toMatchObject({
        color: red,
        pickedColor: { type: "fixed", value: red },
      });
    });

    it("useRangeColors gives the reference to a library color once the color loads", async () => {
      const created = await createPlot();
      const { key } = await client.colors.create({
        name: `lp_${uuid.create()}`,
        light: "#112233",
      });
      const stored = { type: "named" as const, key };
      const range = { variant: "key" as const, key: uuid.create(), color: stored };
      await client.linePlots.dispatch(created.key, [lineplot.addRange({ range })]);
      const cold = await createColdWrapper();
      const { result: plot } = await renderHookSuspended(
        () => LinePlot.use({ key: created.key }),
        { wrapper: cold },
      );
      await waitFor(() => expect(plot.current?.ranges).toHaveLength(1));
      const renders: LinePlot.ResolvedColor[] = [];
      renderHook(() => renders.push(...LinePlot.useRangeColors({ key: created.key })), {
        wrapper: cold,
      });
      await waitFor(() => expect(renders.at(-1)?.pickedColor).toEqual(stored));
      expect(renders.at(-1)?.color).toEqual(color.construct("#112233"));
      expect(renders[0].pickedColor).toBeUndefined();
    });

    it("useYAxisChannels returns one axis's channels and updates after setChannels", async () => {
      const keys = [await createChannel(), await createChannel()];
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        channels: LinePlot.useYAxisChannels({ key: created.key, axisKey: "y1" }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.channels).toEqual([]);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.setChannels({ axisKey: "y1", channels: keys })],
        });
      });
      await waitFor(() => expect(result.current.channels).toEqual(keys));
    });

    it("useXAxisChannel returns the single x channel and updates after setXChannel", async () => {
      const key = await createChannel();
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        channel: LinePlot.useXAxisChannel({ key: created.key, axisKey: "x1" }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.channel).toBeUndefined();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.setXChannel({ channel: key, kind: { type: "value" } })],
        });
      });
      await waitFor(() => expect(result.current.channel).toEqual(key));
    });

    it("useRanges updates after setRanges replaces a window", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        ranges: LinePlot.useRanges({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      const ref = {
        variant: "window" as const,
        window: { variant: "dynamic" as const, timeSpan: 60e9 },
      };
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.setRanges({ ranges: [ref] })],
        });
      });
      await waitFor(() =>
        expect(result.current.ranges).toEqual([expect.objectContaining(ref)]),
      );
    });

    it("useAxisKeys returns displayed axes and updates as channels appear", async () => {
      const key = await createChannel();
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        axisKeys: LinePlot.useAxisKeys({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.axisKeys).toEqual(["x1", "y1"]);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.setChannels({ axisKey: "y2", channels: [key] })],
        });
      });
      await waitFor(() => expect(result.current.axisKeys).toEqual(["x1", "y1", "y2"]));
    });

    it("useAxes / useAxis return per-axis data and update on dispatch", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        axes: LinePlot.useAxes({ key: created.key }),
        axis: LinePlot.useAxis({ key: created.key, axisKey: "y1" }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.axis.key).toEqual("y1");
      expect(result.current.axes.y1.key).toEqual("y1");
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setAxisLabel({
              key: result.current.axis.key,
              label: "Pressure",
            }),
          ],
        });
      });
      await waitFor(() => {
        expect(result.current.axis.label).toEqual("Pressure");
        expect(result.current.axes.y1.label).toEqual("Pressure");
      });
    });

    it("useLines / useLine / useLineKeys reflect setLine", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        lines: LinePlot.useLines({ key: created.key }),
        keys: LinePlot.useLineKeys({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.lines).toEqual([]);
      expect(result.current.keys).toEqual([]);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setLine({
              line: {
                key: "ln-1",
                yAxis: "y1",
                yChannel: 1,
                color: { type: "fixed", value: color.construct("#00aaff") },
                strokeWidth: 2,
                aggregation: "min_max",
                detail: "medium",
              },
            }),
          ],
        });
      });
      await waitFor(() => {
        expect(result.current.lines).toHaveLength(1);
        expect(result.current.keys).toEqual(["ln-1"]);
      });

      const { result: line } = renderHook(
        () => LinePlot.useLine({ key: created.key, lineKey: "ln-1" }),
        { wrapper },
      );
      expect(line.current.color).toEqual(color.construct("#00aaff"));
      expect(line.current.pickedColor).toEqual({
        type: "fixed",
        value: color.construct("#00aaff"),
      });
    });

    it("useLine labels a line whose y channel is deleted, unless the user named it", async () => {
      const created = await createPlot();
      const channel = await createChannel();
      const line = {
        yAxis: "y1" as const,
        yChannel: channel,
        strokeWidth: 2,
        aggregation: "min_max" as const,
        detail: "medium" as const,
      };
      const { result } = await loadAndUse(created.key, () => ({
        keys: LinePlot.useLineKeys({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setLine({ line: { ...line, key: "auto" } }),
            lineplot.setLine({ line: { ...line, key: "own", label: "Feed" } }),
          ],
        });
      });
      await waitFor(() => expect(result.current.keys).toEqual(["auto", "own"]));
      const { result: labels } = renderHook(
        () =>
          ["auto", "own"].map(
            (lineKey) => LinePlot.useLine({ key: created.key, lineKey }).label,
          ),
        { wrapper },
      );
      const { name } = await client.channels.retrieve(channel);
      await waitFor(() => expect(labels.current).toEqual([name, "Feed"]));
      await act(async () => await client.channels.delete(channel));
      await waitFor(() => expect(labels.current).toEqual(["Deleted channel", "Feed"]));
    });

    it("useRules / useRule reflect setRule and removeRule", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        rules: LinePlot.useRules({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.rules).toEqual([]);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setRule({
              rule: {
                key: "rl-1",
                label: "max",
                color: { type: "fixed", value: color.construct("#ff0000") },
                axis: "y1",
                lineWidth: 1,
                lineDash: 0,
                units: "psi",
                position: 4.5,
              },
            }),
          ],
        });
      });
      await waitFor(() => expect(result.current.rules).toHaveLength(1));

      const { result: rule, unmount } = renderHook(
        () => LinePlot.useRule({ key: created.key, ruleKey: "rl-1" }),
        { wrapper },
      );
      expect(rule.current.position).toEqual(4.5);
      unmount();

      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.removeRule({ key: "rl-1" })],
        });
      });
      await waitFor(() => expect(result.current.rules).toEqual([]));
    });

    it("useRule shows the series color that the Core stores on a rule with no color", async () => {
      const [first] = await retrieveSeries();
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        rules: LinePlot.useRules({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setRule({
              rule: {
                key: "rl-1",
                label: "max",
                axis: "y1",
                lineWidth: 1,
                lineDash: 0,
                units: "psi",
                position: 4.5,
              },
            }),
          ],
        });
      });
      await waitFor(() => expect(result.current.rules).toHaveLength(1));

      const { result: rule } = renderHook(
        () => LinePlot.useRule({ key: created.key, ruleKey: "rl-1" }),
        { wrapper },
      );
      await waitFor(() =>
        expect(rule.current.pickedColor).toEqual({ type: "named", key: first.key }),
      );
      expect(rule.current.color).toEqual(first.light);
    });

    const setLine = (line: lineplot.Line) => lineplot.setLine({ line });
    const LINE_BASE = {
      yAxis: "y1",
      yChannel: 1,
      strokeWidth: 2,
      aggregation: "min_max",
      detail: "medium",
    } as const;

    it("useLines repaints a line when its named color changes", async () => {
      const named = await client.colors.create({
        name: `lp_${uuid.create()}`,
        light: "#112233",
      });
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        lines: LinePlot.useLines({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            setLine({
              ...LINE_BASE,
              key: "ln-1",
              color: { type: "named", key: named.key },
            }),
          ],
        });
      });
      await waitFor(() =>
        expect(result.current.lines[0]?.color).toEqual(color.construct("#112233")),
      );
      await client.colors.dispatch(
        named.key,
        colorClient.set({ path: ["light"], value: color.construct("#998877") }),
      );
      await waitFor(() =>
        expect(result.current.lines[0]?.color).toEqual(color.construct("#998877")),
      );
    });

    it("useLines shows the first unused series color that the Core stores on a line", async () => {
      const [first, second] = await retrieveSeries();
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        lines: LinePlot.useLines({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            setLine({
              ...LINE_BASE,
              key: "ln-1",
              color: { type: "named", key: first.key },
            }),
            setLine({ ...LINE_BASE, key: "ln-2", yChannel: 2 }),
          ],
        });
      });
      // The line paints its series color before the Core's stored color returns.
      await waitFor(() => {
        expect(result.current.lines.map((l) => l.color)).toEqual([
          first.light,
          second.light,
        ]);
        expect(result.current.lines[1].pickedColor).toEqual({
          type: "named",
          key: second.key,
        });
      });
    });

    it("useLines shows the series color that the Core stores on an added line", async () => {
      const [first] = await retrieveSeries();
      const created = await createPlot();
      const channel = await createChannel();
      const { result } = await loadAndUse(created.key, () => ({
        lines: LinePlot.useLines({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.addChannel({ axisKey: "y1", channel })],
        });
      });
      await waitFor(() =>
        expect(result.current.lines[0]?.pickedColor).toEqual({
          type: "named",
          key: first.key,
        }),
      );
      expect(result.current.lines[0].color).toEqual(first.light);
    });

    it("useLineCount reflects the number of lines", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        count: LinePlot.useLineCount({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.count).toEqual(0);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setLine({
              line: {
                key: "ln-count",
                yAxis: "y1",
                yChannel: 1,
                color: { type: "fixed", value: color.construct("#00aaff") },
                strokeWidth: 2,
                aggregation: "min_max",
                detail: "medium",
              },
            }),
          ],
        });
      });
      await waitFor(() => expect(result.current.count).toEqual(1));
    });

    it("useXAxisKeys keeps x1 as useYAxisKeys adds y2", async () => {
      const y = await createChannel();
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        xKeys: LinePlot.useXAxisKeys({ key: created.key }),
        yKeys: LinePlot.useYAxisKeys({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.xKeys).toEqual(["x1"]);
      expect(result.current.yKeys).toEqual(["y1"]);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.addChannel({ axisKey: "y2", channel: y })],
        });
      });
      await waitFor(() => {
        expect(result.current.xKeys).toEqual(["x1"]);
        expect(result.current.yKeys).toEqual(["y1", "y2"]);
      });
    });

    it("useXAxis returns the axis config and updates on dispatch", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        xAxis: LinePlot.useXAxis({ key: created.key, axisKey: "x1" }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.xAxis.key).toEqual("x1");
      expect(result.current.xAxis.bounds).toBeUndefined();
      expect(result.current.xAxis.kind).toEqual({ type: "time", mode: "absolute" });
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.setAxisLabel({ key: "x1", label: "Time" })],
        });
      });
      await waitFor(() => expect(result.current.xAxis.label).toEqual("Time"));
    });

    it("useXAxis returns the value kind of a non-timestamp channel", async () => {
      const suffix = uuid.create().replace(/-/g, "");
      const data = await client.channels.create({
        name: `lp_data_${suffix}`,
        dataType: DataType.FLOAT32,
      });
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        xAxis: LinePlot.useXAxis({ key: created.key, axisKey: "x1" }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.xAxis.kind.type).toEqual("time");
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.setXChannel(lineplot.xChannelPayload(data))],
        });
      });
      await waitFor(() => expect(result.current.xAxis.kind).toEqual({ type: "value" }));
    });

    it("useYAxis returns axis, channels, and lineKeys", async () => {
      const key = await createChannel();
      const created = await createPlot();
      const lineKey = lineplot.lineKey(created.key, {
        yAxis: "y1",
        yChannel: key,
      });
      const { result } = await loadAndUse(created.key, () => ({
        yAxis: LinePlot.useYAxis({ key: created.key, axisKey: "y1" }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.yAxis.axis.key).toEqual("y1");
      expect(result.current.yAxis.channels).toEqual([]);
      expect(result.current.yAxis.lineKeys).toEqual([]);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.addChannel({ axisKey: "y1", channel: key }),
            lineplot.setLine({
              line: {
                key: lineKey,
                yAxis: "y1",
                yChannel: key,
                color: { type: "fixed", value: color.construct("#00aaff") },
                strokeWidth: 2,
                aggregation: "min_max",
                detail: "medium",
              },
            }),
          ],
        });
      });
      await waitFor(() => {
        expect(result.current.yAxis.channels).toEqual([key]);
        expect(result.current.yAxis.lineKeys).toEqual([lineKey]);
      });
    });

    it("useAxisRuleKeys returns the keys of rules on the given axis", async () => {
      const created = await createPlot();
      const { result } = await loadAndUse(created.key, () => ({
        y1Keys: LinePlot.useAxisRuleKeys({ key: created.key, axisKey: "y1" }),
        y2Keys: LinePlot.useAxisRuleKeys({ key: created.key, axisKey: "y2" }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.y1Keys).toEqual([]);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setRule({
              rule: {
                key: "rule-y1",
                label: "max",
                color: { type: "fixed", value: color.construct("#ff0000") },
                axis: "y1",
                lineWidth: 1,
                lineDash: 0,
                units: "psi",
                position: 4.5,
              },
            }),
          ],
        });
      });
      await waitFor(() => expect(result.current.y1Keys).toEqual(["rule-y1"]));
      expect(result.current.y2Keys).toEqual([]);
    });
  });

  describe("selector stability", () => {
    const createPlot = async () => {
      const proj = await client.projects.create({
        name: `stability_ws_${uuid.create()}`,
      });
      return await client.linePlots.create({
        project: proj.key,
        name: "stability_test",
      });
    };

    const loadAndCount = async <T>(key: string, hook: () => T) => {
      const retrieve = await renderHookSuspended(() => LinePlot.use({ key }), {
        wrapper,
      });
      await waitFor(() => expect(retrieve.result.current).toBeDefined());
      let renderCount = 0;
      const { result } = renderHook(
        () => {
          renderCount++;
          return hook();
        },
        { wrapper },
      );
      return { result, renderCount: () => renderCount };
    };

    it("useTitle keeps a stable reference across an unrelated edit", async () => {
      const key = await createChannel();
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        title: LinePlot.useTitle({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      const firstTitle = result.current.title;
      const countBefore = renderCount();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.addChannel({ axisKey: "y1", channel: key })],
        });
      });
      expect(result.current.title).toBe(firstTitle);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useYAxisKeys stays stable when a channel is added to an already-displayed axis", async () => {
      const key = await createChannel();
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        yKeys: LinePlot.useYAxisKeys({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.yKeys).toEqual(["y1"]);
      const firstKeys = result.current.yKeys;
      const countBefore = renderCount();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.addChannel({ axisKey: "y1", channel: key })],
        });
      });
      expect(result.current.yKeys).toBe(firstKeys);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useLineKeys stays stable when a line's style changes", async () => {
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        keys: LinePlot.useLineKeys({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setLine({
              line: {
                key: "ln-stable",
                yAxis: "y1",
                yChannel: 1,
                color: { type: "fixed", value: color.construct("#00aaff") },
                strokeWidth: 2,
                aggregation: "min_max",
                detail: "medium",
              },
            }),
          ],
        });
      });
      await waitFor(() => expect(result.current.keys).toEqual(["ln-stable"]));
      const firstKeys = result.current.keys;
      const countBefore = renderCount();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setLineColor({
              key: "ln-stable",
              color: { type: "fixed", value: color.construct("#ff0000") },
            }),
          ],
        });
      });
      expect(result.current.keys).toBe(firstKeys);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useAxisRuleKeys stays stable when a rule's position changes", async () => {
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        keys: LinePlot.useAxisRuleKeys({ key: created.key, axisKey: "y1" }),
        dispatch: LinePlot.useDispatch(),
      }));
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setRule({
              rule: {
                key: "rule-stable",
                label: "max",
                color: { type: "fixed", value: color.construct("#ff0000") },
                axis: "y1",
                lineWidth: 1,
                lineDash: 0,
                units: "psi",
                position: 4.5,
              },
            }),
          ],
        });
      });
      await waitFor(() => expect(result.current.keys).toEqual(["rule-stable"]));
      const firstKeys = result.current.keys;
      const countBefore = renderCount();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.setRulePosition({ key: "rule-stable", position: 9.9 })],
        });
      });
      expect(result.current.keys).toBe(firstKeys);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useName stays stable across an unrelated edit", async () => {
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        name: LinePlot.useName({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      const firstName = result.current.name;
      const countBefore = renderCount();
      await changeTitle(result.current.dispatch, created.key);
      expect(result.current.name).toBe(firstName);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useLegend keeps a stable reference across an unrelated edit", async () => {
      const key = await createChannel();
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        legend: LinePlot.useLegend({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      const firstLegend = result.current.legend;
      const countBefore = renderCount();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.addChannel({ axisKey: "y1", channel: key })],
        });
      });
      expect(result.current.legend).toBe(firstLegend);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useRanges keeps a stable reference across an unrelated edit", async () => {
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        ranges: LinePlot.useRanges({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      const firstRanges = result.current.ranges;
      const countBefore = renderCount();
      await changeTitle(result.current.dispatch, created.key);
      expect(result.current.ranges).toBe(firstRanges);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useAxes keeps a stable reference across an unrelated edit", async () => {
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        axes: LinePlot.useAxes({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      const firstAxes = result.current.axes;
      const countBefore = renderCount();
      await changeTitle(result.current.dispatch, created.key);
      expect(result.current.axes).toBe(firstAxes);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useAxis keeps a stable reference when a different axis changes", async () => {
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        axis: LinePlot.useAxis({ key: created.key, axisKey: "y1" }),
        dispatch: LinePlot.useDispatch(),
      }));
      const firstAxis = result.current.axis;
      const countBefore = renderCount();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.setAxisLabel({ key: "x1", label: "Time" })],
        });
      });
      expect(result.current.axis).toBe(firstAxis);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useXAxisKeys stays stable when a channel is added to an already-displayed axis", async () => {
      const key = await createChannel();
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        xKeys: LinePlot.useXAxisKeys({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.xKeys).toEqual(["x1"]);
      const firstKeys = result.current.xKeys;
      const countBefore = renderCount();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.addChannel({ axisKey: "y1", channel: key })],
        });
      });
      expect(result.current.xKeys).toBe(firstKeys);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useXAxis keeps a stable reference across an unrelated edit", async () => {
      const key = await createChannel();
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        xAxis: LinePlot.useXAxis({ key: created.key, axisKey: "x1" }),
        dispatch: LinePlot.useDispatch(),
      }));
      expect(result.current.xAxis.kind.type).toEqual("time");
      const firstXAxis = result.current.xAxis;
      const countBefore = renderCount();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.addChannel({ axisKey: "y1", channel: key })],
        });
      });
      expect(result.current.xAxis).toBe(firstXAxis);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useYAxis keeps a stable reference across an unrelated edit", async () => {
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        yAxis: LinePlot.useYAxis({ key: created.key, axisKey: "y1" }),
        dispatch: LinePlot.useDispatch(),
      }));
      const firstYAxis = result.current.yAxis;
      const countBefore = renderCount();
      await changeTitle(result.current.dispatch, created.key);
      expect(result.current.yAxis).toBe(firstYAxis);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useLineCount stays stable across an edit that does not change the count", async () => {
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        count: LinePlot.useLineCount({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setLine({
              line: {
                key: "ln-count-stable",
                yAxis: "y1",
                yChannel: 1,
                color: { type: "fixed", value: color.construct("#00aaff") },
                strokeWidth: 2,
                aggregation: "min_max",
                detail: "medium",
              },
            }),
          ],
        });
      });
      await waitFor(() => expect(result.current.count).toEqual(1));
      const countBefore = renderCount();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setLineColor({
              key: "ln-count-stable",
              color: { type: "fixed", value: color.construct("#ff0000") },
            }),
          ],
        });
      });
      expect(result.current.count).toEqual(1);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useLines keeps a stable reference across an unrelated edit", async () => {
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        lines: LinePlot.useLines({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setLine({
              line: {
                key: "ln-lines-stable",
                yAxis: "y1",
                yChannel: 1,
                color: { type: "fixed", value: color.construct("#00aaff") },
                strokeWidth: 2,
                aggregation: "min_max",
                detail: "medium",
              },
            }),
          ],
        });
      });
      await waitFor(() => expect(result.current.lines).toHaveLength(1));
      const firstLines = result.current.lines;
      const countBefore = renderCount();
      await changeTitle(result.current.dispatch, created.key);
      expect(result.current.lines).toBe(firstLines);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useRules keeps a stable reference across an unrelated edit", async () => {
      const created = await createPlot();
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        rules: LinePlot.useRules({ key: created.key }),
        dispatch: LinePlot.useDispatch(),
      }));
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setRule({
              rule: {
                key: "rl-rules-stable",
                label: "max",
                color: { type: "fixed", value: color.construct("#ff0000") },
                axis: "y1",
                lineWidth: 1,
                lineDash: 0,
                units: "psi",
                position: 4.5,
              },
            }),
          ],
        });
      });
      await waitFor(() => expect(result.current.rules).toHaveLength(1));
      const firstRules = result.current.rules;
      const countBefore = renderCount();
      await changeTitle(result.current.dispatch, created.key);
      expect(result.current.rules).toBe(firstRules);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useLine keeps a stable reference when a different line changes", async () => {
      const suffix = uuid.create().replace(/-/g, "");
      const chA = await client.channels.create({
        name: `lnstab_a_${suffix}`,
        dataType: DataType.FLOAT32,
      });
      const chB = await client.channels.create({
        name: `lnstab_b_${suffix}`,
        dataType: DataType.FLOAT32,
      });
      const created = await createPlot();
      const lineA = lineplot.lineKey(created.key, {
        yAxis: "y1",
        yChannel: chA.key,
      });
      const lineB = lineplot.lineKey(created.key, {
        yAxis: "y1",
        yChannel: chB.key,
      });
      const setup = await renderHookSuspended(
        () => ({
          retrieve: LinePlot.use({ key: created.key }),
          dispatch: LinePlot.useDispatch(),
        }),
        { wrapper },
      );
      await waitFor(() => expect(setup.result.current.retrieve).toBeDefined());
      await act(async () => {
        await setup.result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setLine({
              line: {
                key: lineA,
                yAxis: "y1",
                yChannel: chA.key,
                color: { type: "fixed", value: color.construct("#00aaff") },
                strokeWidth: 2,
                aggregation: "min_max",
                detail: "medium",
              },
            }),
            lineplot.setLine({
              line: {
                key: lineB,
                yAxis: "y1",
                yChannel: chB.key,
                color: { type: "fixed", value: color.construct("#ff8800") },
                strokeWidth: 2,
                aggregation: "min_max",
                detail: "medium",
              },
            }),
          ],
        });
      });
      let renderCount = 0;
      const { result } = renderHook(
        () => {
          renderCount++;
          return {
            line: LinePlot.useLine({ key: created.key, lineKey: lineA }),
            dispatch: LinePlot.useDispatch(),
          };
        },
        { wrapper },
      );
      const [first] = await retrieveSeries();
      await waitFor(() => {
        expect(result.current.line.label).toEqual(`lnstab_a_${suffix}`);
        expect(result.current.line.autoColor).toEqual(first.light);
      });
      const firstLine = result.current.line;
      const countBefore = renderCount;
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setLineColor({
              key: lineB,
              color: { type: "fixed", value: color.construct("#00ff00") },
            }),
          ],
        });
      });
      expect(result.current.line).toBe(firstLine);
      expect(renderCount).toEqual(countBefore);
    });

    it("useRule keeps a stable reference when a different rule changes", async () => {
      const created = await createPlot();
      const setup = await renderHookSuspended(
        () => ({
          retrieve: LinePlot.use({ key: created.key }),
          dispatch: LinePlot.useDispatch(),
        }),
        { wrapper },
      );
      await waitFor(() => expect(setup.result.current.retrieve).toBeDefined());
      await act(async () => {
        await setup.result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            lineplot.setRule({
              rule: {
                key: "rl-a",
                label: "a",
                color: { type: "fixed", value: color.construct("#ff0000") },
                axis: "y1",
                lineWidth: 1,
                lineDash: 0,
                units: "psi",
                position: 1,
              },
            }),
            lineplot.setRule({
              rule: {
                key: "rl-b",
                label: "b",
                color: { type: "fixed", value: color.construct("#00ff00") },
                axis: "y1",
                lineWidth: 1,
                lineDash: 0,
                units: "psi",
                position: 2,
              },
            }),
          ],
        });
      });
      let renderCount = 0;
      const { result } = renderHook(
        () => {
          renderCount++;
          return {
            rule: LinePlot.useRule({ key: created.key, ruleKey: "rl-a" }),
            dispatch: LinePlot.useDispatch(),
          };
        },
        { wrapper },
      );
      await waitFor(() => expect(result.current.rule?.position).toEqual(1));
      const firstRule = result.current.rule;
      const countBefore = renderCount;
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [lineplot.setRulePosition({ key: "rl-b", position: 9 })],
        });
      });
      expect(result.current.rule).toBe(firstRule);
      expect(renderCount).toEqual(countBefore);
    });
  });

  describe("color changes", () => {
    // Each hook shows one element whose stored color is the named color `shown`.
    interface Shown {
      value: unknown;
      color: color.Color | undefined;
    }
    interface Hook {
      name: string;
      use: (key: string, lineKey: string) => Shown;
    }
    const entry = <T>(
      name: string,
      use: (key: string, lineKey: string) => T,
      colorOf: (value: T) => color.Color | undefined,
    ): Hook => ({
      name,
      use: (key, lineKey) => {
        const value = use(key, lineKey);
        return { value, color: colorOf(value) };
      },
    });
    const HOOKS = [
      entry(
        "useLine",
        (key, lineKey) => LinePlot.useLine({ key, lineKey }),
        (l) => l.color,
      ),
      entry(
        "useLines",
        (key) => LinePlot.useLines({ key }),
        (l) => l[0]?.color,
      ),
      entry(
        "useRule",
        (key) => LinePlot.useRule({ key, ruleKey: "rl-a" }),
        (r) => r.color,
      ),
      entry(
        "useRules",
        (key) => LinePlot.useRules({ key }),
        (r) => r[0]?.color,
      ),
      entry(
        "useRangeColors",
        (key) => LinePlot.useRangeColors({ key }),
        (c) => c[0]?.color,
      ),
    ];

    const createNamed = async (hex: string) =>
      await client.colors.create({
        name: `stab_${uuid.create()}`,
        light: color.construct(hex),
      });

    const setLight = async (key: string, hex: string) =>
      await client.colors.dispatch(
        key,
        colorClient.set({ path: ["light"], value: color.construct(hex) }),
      );

    const setup = async (hook: Hook) => {
      const shown = await createNamed("#ff0000");
      const other = await createNamed("#00ff00");
      const stored = { type: "named" as const, key: shown.key };
      const yChannel = await createChannel();
      const proj = await client.projects.create({ name: `color_ws_${uuid.create()}` });
      const plot = await client.linePlots.create({ project: proj.key, name: "colors" });
      const lineKey = lineplot.lineKey(plot.key, {
        yAxis: "y1",
        yChannel,
      });
      const retrieve = await renderHookSuspended(
        () => ({
          plot: LinePlot.use({ key: plot.key }),
          dispatch: LinePlot.useDispatch(),
        }),
        { wrapper },
      );
      await waitFor(() => expect(retrieve.result.current.plot).toBeDefined());
      await act(async () => {
        await retrieve.result.current.dispatch.dispatchAsync({
          key: plot.key,
          actions: [
            lineplot.setLine({
              line: {
                key: lineKey,
                label: "a",
                yAxis: "y1",
                yChannel,
                color: stored,
                strokeWidth: 2,
                aggregation: "min_max",
                detail: "medium",
              },
            }),
            lineplot.setRule({
              rule: {
                key: "rl-a",
                label: "a",
                color: stored,
                axis: "y1",
                lineWidth: 1,
                lineDash: 0,
                units: "psi",
                position: 1,
              },
            }),
            lineplot.addRange({
              range: { variant: "key", key: uuid.create(), color: stored },
            }),
          ],
        });
      });
      let renders = 0;
      const { result } = renderHook(
        () => {
          renders++;
          return hook.use(plot.key, lineKey);
        },
        { wrapper },
      );
      const colors = renderHook(() => Color.useResultList({}), { wrapper });
      const red = color.construct("#ff0000");
      await waitFor(() => expect(result.current.color).toEqual(red));
      // The list shows a change once every hook has seen it.
      const listed = async (key: string, hex: string) =>
        await waitFor(() => {
          const found = colors.result.current.data?.find((c) => c.key === key);
          expect(found?.light).toEqual(color.construct(hex));
        });
      return { result, renders: () => renders, shown, other, listed };
    };

    describe.each(HOOKS)("$name", (hook) => {
      it("should keep a stable reference when an unrelated color is created", async () => {
        const { result, renders, listed } = await setup(hook);
        const first = result.current.value;
        const count = renders();
        const created = await createNamed("#123456");
        await listed(created.key, "#123456");
        expect(result.current.value).toBe(first);
        expect(renders()).toEqual(count);
      });

      it("should keep a stable reference when another named color changes", async () => {
        const { result, renders, other, listed } = await setup(hook);
        const first = result.current.value;
        const count = renders();
        await setLight(other.key, "#0000ff");
        await listed(other.key, "#0000ff");
        expect(result.current.value).toBe(first);
        expect(renders()).toEqual(count);
      });

      it("should return a new value when the color that it shows changes", async () => {
        const { result, shown } = await setup(hook);
        const first = result.current.value;
        await setLight(shown.key, "#0000ff");
        await waitFor(() =>
          expect(result.current.color).toEqual(color.construct("#0000ff")),
        );
        expect(result.current.value).not.toBe(first);
      });
    });
  });
});
