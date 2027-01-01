// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { label, ranger } from "@synnaxlabs/client";
import {
  createTestClient,
  dispatchesTo,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { color, id, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { PropsWithChildren } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Flux } from "@/flux";
import { Ranger } from "@/ranger";
import {
  createAsyncSynnaxWrapper,
  expectCachedRender,
  renderHookSuspended,
} from "@/testutil";

const path = Ranger.formPath;
const created = Ranger.createFormPath;
const pair = Ranger.metadataFormPath;

const client = createTestClient();

const createRange = async (name: string): Promise<ranger.Range> =>
  await client.ranges.create({
    name,
    timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
  });

/** Records the order in which a metadata mutation's callbacks run. */
const trackOrder = () => {
  const order: string[] = [];
  const callbacks = {
    afterOptimistic: ({ data }: { data: { key: string } }) => {
      order.push(`optimistic:${data.key}`);
    },
    afterSuccess: () => {
      order.push("success");
    },
  };
  return { order, callbacks };
};

/** Creates a range with a child and a grandchild. */
const createChain = async (timeRange: TimeRange, topName: string = "top") => {
  const top = await client.ranges.create({ name: topName, timeRange });
  const middle = await client.ranges.create({
    name: "middle",
    timeRange,
    parent: top.key,
  });
  const bottom = await client.ranges.create({
    name: "bottom",
    timeRange,
    parent: middle.key,
  });
  return { top, middle, bottom };
};

describe("queries", () => {
  let controller: AbortController;
  let wrapper: React.FC<PropsWithChildren>;
  beforeEach(async () => {
    controller = new AbortController();
    wrapper = await createAsyncSynnaxWrapper({ client });
  });
  afterEach(() => {
    controller.abort();
  });
  describe("stageWhere", () => {
    const createIn = async (lbl: label.Label, start: TimeStamp, end: TimeStamp) =>
      await client.ranges.create({
        name: "stage",
        timeRange: { start, end },
        labels: [lbl.key],
      });

    it("should list each range in the stage getStage gives it", async () => {
      const lbl = await client.labels.create({
        name: `stage ${id.create()}`,
        color: { type: "fixed", value: color.construct("#000000") },
      });
      const now = TimeStamp.now();
      const toDo = await createIn(lbl, now.add(TimeSpan.HOUR), now.add(TimeSpan.DAY));
      const inProgress = await createIn(
        lbl,
        now.sub(TimeSpan.HOUR),
        now.add(TimeSpan.HOUR),
      );
      const completed = await createIn(
        lbl,
        now.sub(TimeSpan.DAY),
        now.sub(TimeSpan.HOUR),
      );
      const expected = { to_do: toDo, in_progress: inProgress, completed };
      for (const stage of ranger.STAGES) {
        const where = { and: [{ labels: [lbl.key] }, Ranger.stageWhere(stage, now)] };
        const { result } = renderHook(
          () => Flux.useList((c) => c.ranges, { name: "ranges", query: { where } }),
          { wrapper },
        );
        act(() => result.current.more());
        await waitFor(() => expect(result.current.data).toEqual([expected[stage].key]));
        expect(Ranger.getStage(expected[stage].timeRange, now)).toEqual(stage);
      }
    });

    it("should list an unscheduled range only as to do", async () => {
      const lbl = await client.labels.create({
        name: `stage ${id.create()}`,
        color: { type: "fixed", value: color.construct("#000000") },
      });
      const now = TimeStamp.now();
      const planned = await createIn(lbl, TimeStamp.MAX, TimeStamp.MAX);
      expect(Ranger.getStage(planned.timeRange, now)).toEqual("to_do");
      for (const stage of ranger.STAGES) {
        const where = { and: [{ labels: [lbl.key] }, Ranger.stageWhere(stage, now)] };
        const { result } = renderHook(
          () => Flux.useList((c) => c.ranges, { name: "ranges", query: { where } }),
          { wrapper },
        );
        act(() => result.current.more());
        await waitFor(() => expect(result.current.status.variant).toEqual("success"));
        expect(result.current.data).toEqual(stage === "to_do" ? [planned.key] : []);
      }
    });
  });

  describe("useResultMetadata", () => {
    it("should follow a pair set on the range", async () => {
      const rng = await createRange("metadata");
      const { result } = renderHook(
        () => Ranger.useResultMetadata({ rangeKey: rng.key }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.data).toEqual([]));
      await client.ranges.getMetadata(rng.key).create("key", "value");
      await waitFor(() =>
        expect(result.current.data).toEqual([
          { key: "key", value: "value", range: rng.key },
        ]),
      );
    });
  });

  describe("useResultAncestors", () => {
    it("should map each range to its parent up to the top", async () => {
      const timeRange = TimeStamp.now().spanRange(TimeSpan.seconds(1));
      const { top, middle, bottom } = await createChain(timeRange);
      const { result } = renderHook(
        () => Ranger.useResultAncestors({ keys: [bottom.key] }),
        { wrapper },
      );
      await waitFor(() =>
        expect(result.current.data).toEqual({
          [bottom.key]: middle.key,
          [middle.key]: top.key,
          [top.key]: null,
        }),
      );
    });

    it("should follow a move of a range above to a parent it lacks", async () => {
      const timeRange = TimeStamp.now().spanRange(TimeSpan.seconds(1));
      const { top: first, middle, bottom } = await createChain(timeRange, "first");
      const second = await client.ranges.create({ name: "second", timeRange });
      const reader = createTestClient();
      const { result } = renderHook(
        () => Ranger.useResultAncestors({ keys: [bottom.key] }),
        { wrapper: await createAsyncSynnaxWrapper({ client: reader }) },
      );
      await waitFor(() => expect(result.current.data?.[middle.key]).toEqual(first.key));
      await client.ranges.dispatch(
        middle.key,
        ranger.set({ path: ["parent"], value: second.key }),
      );
      await waitFor(() =>
        expect(result.current.data).toEqual({
          [bottom.key]: middle.key,
          [middle.key]: second.key,
          [second.key]: null,
        }),
      );
    });
  });

  describe("useResultList", () => {
    it("should follow a move into the ranges nested in a range", async () => {
      const timeRange = TimeStamp.now().spanRange(TimeSpan.seconds(1));
      const { top, middle, bottom } = await createChain(timeRange);
      const moved = await client.ranges.create({ name: "moved", timeRange });
      const reader = createTestClient();
      const { result } = renderHook(
        () => Ranger.useResultList({ where: { ancestors: [top.key] } }),
        { wrapper: await createAsyncSynnaxWrapper({ client: reader }) },
      );
      const keys = () => result.current.data?.map((r) => r.key).sort();
      await waitFor(() => expect(keys()).toEqual([middle.key, bottom.key].sort()));
      await client.ranges.dispatch(
        moved.key,
        ranger.set({ path: ["parent"], value: bottom.key }),
      );
      await waitFor(() =>
        expect(keys()).toEqual([middle.key, bottom.key, moved.key].sort()),
      );
    });
  });

  describe("useDelete", () => {
    it("should delete a range", async () => {
      const rng = await createRange("delete_hook");
      const { result } = renderHook(() => Ranger.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync(rng.key);
      });
      await expect(client.ranges.retrieve(rng.key)).rejects.toThrow();
    });

    it("should run afterOptimistic before the delete commits", async () => {
      const rng = await createRange("delete_hook_optimistic");
      const order: string[] = [];
      const { result } = renderHook(
        () =>
          Ranger.useDelete({
            afterOptimistic: ({ data }) => {
              order.push(`optimistic:${data as ranger.Key}`);
            },
            afterSuccess: () => {
              order.push("success");
            },
          }),
        { wrapper },
      );
      await act(async () => {
        await result.current.updateAsync(rng.key);
      });
      expect(order).toEqual([`optimistic:${rng.key}`, "success"]);
    });
  });

  describe("useSetTimeRange", () => {
    const start = TimeStamp.seconds(1_700_000_000);
    const createRange = async (name: string) =>
      await client.ranges.create({
        name,
        timeRange: start.spanRange(TimeSpan.seconds(1)),
      });

    it("should set the time range of a range", async () => {
      const rng = await createRange("set_time_range_hook");
      const timeRange = start.spanRange(TimeSpan.seconds(5));
      const { result } = renderHook(() => Ranger.useSetTimeRange(), { wrapper });
      await act(async () => {
        expect(
          await result.current.updateAsync({
            key: rng.key,
            timeRange,
          }),
        ).toBe(true);
      });
      expect((await client.ranges.retrieve(rng.key)).timeRange).toEqual(timeRange);
    });

    it("should keep each stamp exact to the nanosecond", async () => {
      const rng = await createRange("set_time_range_hook_exact");
      const timeRange = new TimeRange(
        start,
        start.add(TimeSpan.nanoseconds(1_000_000_001)),
      );
      const { result } = renderHook(() => Ranger.useSetTimeRange(), { wrapper });
      await act(async () => {
        expect(await result.current.updateAsync({ key: rng.key, timeRange })).toBe(
          true,
        );
      });
      const stored = (await client.ranges.retrieve(rng.key)).timeRange;
      expect(stored.end.valueOf()).toBe(timeRange.end.valueOf());
    });

    it("should reject an end before the start", async () => {
      const rng = await createRange("set_time_range_hook_reversed");
      const { result } = renderHook(() => Ranger.useSetTimeRange(), { wrapper });
      await act(async () => {
        expect(
          await result.current.updateAsync({
            key: rng.key,
            timeRange: { start: rng.timeRange.end.nanoseconds, end: start.nanoseconds },
          }),
        ).toBe(false);
      });
      expect(result.current.status.description).toContain(
        "time_range.start cannot be after time_range.end",
      );
      expect((await client.ranges.retrieve(rng.key)).timeRange).toEqual(rng.timeRange);
    });
  });

  describe("useSetColor", () => {
    it("should set the color of a range", async () => {
      const rng = await createRange("set_color_hook");
      const { result } = renderHook(() => Ranger.useSetColor(), { wrapper });
      await act(async () => {
        expect(
          await result.current.updateAsync({
            key: rng.key,
            color: { type: "fixed", value: color.construct("#ff0000") },
          }),
        ).toBe(true);
      });
      const { color: stored } = await client.ranges.retrieve(rng.key);
      expect(stored).toEqual({ type: "fixed", value: color.construct("#ff0000") });
    });

    it("should clear the color of a range", async () => {
      const rng = await client.ranges.create({
        name: "clear_color_hook",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
        color: { type: "fixed", value: "#00ff00" },
      });
      const { result } = renderHook(() => Ranger.useSetColor(), { wrapper });
      await act(async () => {
        expect(await result.current.updateAsync({ key: rng.key })).toBe(true);
      });
      expect((await client.ranges.retrieve(rng.key)).color).toBeUndefined();
    });
  });

  describe("useSetParent", () => {
    it("should move a range under another, then to the top level", async () => {
      const [top, rng] = await client.ranges.create([
        {
          name: "set_parent_top",
          timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
        },
        {
          name: "set_parent_hook",
          timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
        },
      ]);
      const { result } = renderHook(() => Ranger.useSetParent(), { wrapper });
      await act(async () => {
        expect(
          await result.current.updateAsync({ key: rng.key, parent: top.key }),
        ).toBe(true);
      });
      expect((await client.ranges.retrieve(rng.key)).parent).toEqual(top.key);
      await act(async () => {
        expect(await result.current.updateAsync({ key: rng.key, parent: null })).toBe(
          true,
        );
      });
      expect((await client.ranges.retrieve(rng.key)).parent).toBeUndefined();
    });
  });

  describe("useUpdateMetadata", () => {
    it("should set the value of a pair on the range", async () => {
      const rng = await createRange("set_kv_hook");
      await rng.metadata.create("foo", "old");
      const { result } = renderHook(() => Ranger.useUpdateMetadata(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({
          rangeKey: rng.key,
          range: rng.key,
          key: "foo",
          value: "bar",
        });
      });
      expect(await rng.metadata.list()).toEqual({ foo: "bar" });
    });

    it("should run afterOptimistic before the set commits", async () => {
      const rng = await createRange("set_kv_hook_optimistic");
      await rng.metadata.create("foo", "old");
      const { order, callbacks } = trackOrder();
      const { result } = renderHook(() => Ranger.useUpdateMetadata(callbacks), {
        wrapper,
      });
      await act(async () => {
        await result.current.updateAsync({
          rangeKey: rng.key,
          range: rng.key,
          key: "foo",
          value: "bar",
        });
      });
      expect(order).toEqual(["optimistic:foo", "success"]);
    });
  });

  describe("useDeleteMetadata", () => {
    it("should delete a pair from the range", async () => {
      const rng = await createRange("delete_kv_hook");
      await rng.metadata.create("foo", "bar");
      const { result } = renderHook(() => Ranger.useDeleteMetadata(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ rangeKey: rng.key, key: "foo" });
      });
      expect(await rng.metadata.list()).toEqual({});
    });

    it("should run afterOptimistic before the delete commits", async () => {
      const rng = await createRange("delete_kv_hook_optimistic");
      await rng.metadata.create("foo", "bar");
      const { order, callbacks } = trackOrder();
      const { result } = renderHook(() => Ranger.useDeleteMetadata(callbacks), {
        wrapper,
      });
      await act(async () => {
        await result.current.updateAsync({ rangeKey: rng.key, key: "foo" });
      });
      expect(order).toEqual(["optimistic:foo", "success"]);
    });
  });

  describe("useCreateForm", () => {
    it("should create a range with the trimmed name", async () => {
      const name = `trimmed-${id.create()}`;
      const { result } = renderHook(() => Ranger.useCreateForm({ query: null }), {
        wrapper,
      });
      act(() => {
        result.current.form.set(created.name, ` ${name} `);
        result.current.form.set(
          created.timeRange,
          TimeStamp.now().spanRange(TimeSpan.minutes(5)).string,
        );
      });
      await act(async () => {
        expect(await result.current.saveAsync()).toBe(true);
      });
      expect(result.current.form.value().name).toBe(name);
    });

    it.each(["", "   ", "\t"])("should refuse the blank name %j", (name) => {
      const { result } = renderHook(() => Ranger.useCreateForm({ query: null }), {
        wrapper,
      });
      act(() => {
        result.current.form.set(created.name, name);
      });
      act(() => {
        expect(result.current.form.validate()).toBe(false);
      });
      expect(result.current.form.get(created.name).status.message).toBe(
        "Name is required",
      );
    });

    it("should create a new range", async () => {
      const timeRange = TimeStamp.now().spanRange(TimeSpan.minutes(5));

      const { result } = renderHook(() => Ranger.useCreateForm({ query: null }), {
        wrapper,
      });

      act(() => {
        result.current.form.set(created.name, "newFormRange");
        result.current.form.set(created.timeRange, timeRange.string);
        result.current.form.set(created.color, {
          type: "fixed",
          value: color.construct("#FF0000"),
        });
        result.current.save({ signal: controller.signal });
      });

      await waitFor(() => {
        expect(result.current.form.value().name).toEqual("newFormRange");
        expect(result.current.form.value().timeRange).toEqual(timeRange.string);
        expect(result.current.form.value().color).toEqual({
          type: "fixed",
          value: color.construct("#FF0000"),
        });
        expect(result.current.form.value().key).toBeDefined();
        expect(result.current.form.value().key).not.toEqual("");
      });
    });

    it("should create a new range with labels", async () => {
      const timeRange = TimeStamp.now().spanRange(TimeSpan.minutes(3));
      const label1 = await client.labels.create({
        name: `testLabel1 ${id.create()}`,
        color: { type: "fixed", value: "#00FF00" },
      });
      const label2 = await client.labels.create({
        name: `testLabel2 ${id.create()}`,
        color: { type: "fixed", value: "#0000FF" },
      });

      const { result } = renderHook(() => Ranger.useCreateForm({ query: null }), {
        wrapper,
      });

      act(() => {
        result.current.form.set(created.name, "labeledRange");
        result.current.form.set(created.timeRange, timeRange.string);
        result.current.form.set(created.labels, [label1.key, label2.key]);
        result.current.save({ signal: controller.signal });
      });

      await waitFor(() => {
        expect(result.current.form.value().name).toEqual("labeledRange");
        expect(result.current.form.value().labels).toEqual([label1.key, label2.key]);
        expect(result.current.form.value().key).toBeDefined();
      });
    });

    it("should create a new range with a parent", async () => {
      const parentRange = await client.ranges.create({
        name: "parentRange",
        timeRange: TimeStamp.now().spanRange(TimeSpan.hours(1)),
      });
      const childTimeRange = TimeStamp.now().spanRange(TimeSpan.minutes(30));

      const { result } = renderHook(() => Ranger.useCreateForm({ query: null }), {
        wrapper,
      });

      act(() => {
        result.current.form.set(created.name, "childRange");
        result.current.form.set(created.timeRange, childTimeRange.string);
        result.current.form.set(created.parent, parentRange.key);
        result.current.save({ signal: controller.signal });
      });

      await waitFor(() => {
        expect(result.current.form.value().name).toEqual("childRange");
        expect(result.current.form.value().parent).toEqual(parentRange.key);
        expect(result.current.form.value().key).toBeDefined();
      });
    });

    it("should handle form with default values", async () => {
      const { result } = renderHook(() => Ranger.useCreateForm({ query: null }), {
        wrapper,
      });

      expect(result.current.form.value().name).toEqual("");
      expect(result.current.form.value().key).toBeUndefined();
      expect(result.current.form.value().labels).toEqual([]);
      expect(result.current.form.value().parent).toEqual("");
      expect(result.current.form.value().timeRange).toEqual({ start: "0", end: "0" });
    });

    it("should handle complex range operations", async () => {
      const parentRange = await client.ranges.create({
        name: "complexParent",
        timeRange: TimeStamp.now().spanRange(TimeSpan.hours(3)),
      });

      const label = await client.labels.create({
        name: `complexLabel ${id.create()}`,
        color: { type: "fixed", value: "#123456" },
      });

      const { result } = renderHook(() => Ranger.useCreateForm({ query: null }), {
        wrapper,
      });

      const complexTimeRange = TimeStamp.now().spanRange(TimeSpan.minutes(45));

      act(() => {
        result.current.form.set(created.name, "complexRange");
        result.current.form.set(created.timeRange, complexTimeRange.string);
        result.current.form.set(created.parent, parentRange.key);
        result.current.form.set(created.labels, [label.key]);
        result.current.form.set(created.color, {
          type: "fixed",
          value: color.construct("#654321"),
        });
        result.current.save({ signal: controller.signal });
      });

      await waitFor(() => {
        expect(result.current.form.value().name).toEqual("complexRange");
        expect(result.current.form.value().parent).toEqual(parentRange.key);
        expect(result.current.form.value().labels).toContain(label.key);
        expect(result.current.form.value().color).toEqual({
          type: "fixed",
          value: color.construct("#654321"),
        });
        expect(result.current.form.value().timeRange).toEqual(complexTimeRange.string);
        expect(result.current.form.value().key).toBeDefined();
      });
    });

    it("should handle time range modifications", async () => {
      const initialTimeRange = TimeStamp.now().spanRange(TimeSpan.minutes(10));
      const { result } = renderHook(() => Ranger.useCreateForm({ query: null }), {
        wrapper,
      });

      act(() => {
        result.current.form.set(created.name, "timeRangeTest");
        result.current.form.set(created.timeRange, initialTimeRange.string);
        result.current.save({ signal: controller.signal });
      });

      await waitFor(() => {
        expect(result.current.form.value().timeRange).toEqual(initialTimeRange.string);
      });

      const modifiedTimeRange = TimeStamp.now().spanRange(TimeSpan.minutes(20));
      act(() => {
        result.current.form.set(created.timeRange, modifiedTimeRange.string);
        result.current.save({ signal: controller.signal });
      });

      await waitFor(() => {
        expect(result.current.form.value().timeRange).toEqual(modifiedTimeRange.string);
      });
    });

    it("should handle parent relationship changes", async () => {
      const parent1 = await client.ranges.create({
        name: "parent1",
        timeRange: TimeStamp.now().spanRange(TimeSpan.hours(1)),
      });
      const parent2 = await client.ranges.create({
        name: "parent2",
        timeRange: TimeStamp.now().spanRange(TimeSpan.hours(2)),
      });

      const { result } = renderHook(() => Ranger.useCreateForm({ query: null }), {
        wrapper,
      });

      const timeRange = TimeStamp.now().spanRange(TimeSpan.minutes(30));

      act(() => {
        result.current.form.set(created.name, "parentChangeTest");
        result.current.form.set(created.timeRange, timeRange.string);
        result.current.form.set(created.parent, parent1.key);
        result.current.save({ signal: controller.signal });
      });

      await waitFor(() => {
        expect(result.current.form.value().parent).toEqual(parent1.key);
      });

      act(() => {
        result.current.form.set(created.parent, parent2.key);
        result.current.save({ signal: controller.signal });
      });

      await waitFor(() => {
        expect(result.current.form.value().parent).toEqual(parent2.key);
      });
    });
  });

  describe("useCreateMetadataForm", () => {
    const renderCreateMetadataForm = async (name: string) => {
      const rng = await createRange(name);
      const { result } = renderHook(
        () =>
          Ranger.useCreateMetadataForm({
            query: null,
            initialValues: { key: "", value: "", range: rng.key },
          }),
        { wrapper },
      );
      const fill = (key: string, value: string): void =>
        act(() => {
          result.current.form.set(pair.key, key);
          result.current.form.set(pair.value, value);
        });
      return { rng, result, fill };
    };

    it("should set the pair on the range when it saves", async () => {
      const { rng, result, fill } = await renderCreateMetadataForm("kv_create");
      fill("operator", "Ada");
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect(await rng.metadata.get("operator")).toBe("Ada");
    });

    it.each([
      ["a word", "operator", "operator already exists"],
      ["a name with its own case", "pH", "pH already exists"],
      ["a name with an underscore", "vehicle_id", "vehicle_id already exists"],
    ])("should refuse an existing key that is %s", async (_, key, message) => {
      const { rng, result, fill } = await renderCreateMetadataForm("kv_existing");
      await rng.metadata.create(key, "Ada");
      // The form keeps a refusal only when a field shows the key.
      act(() => {
        result.current.form.addFocusHandler(pair.key, () => {});
      });
      fill(key, "Grace");
      await act(async () => expect(await result.current.saveAsync()).toBe(false));
      expect(result.current.form.get(pair.key).status.message).toBe(message);
      expect(await rng.metadata.get(key)).toBe("Ada");
    });

    it("should fail with Key is required for a blank key", async () => {
      const { rng, result, fill } = await renderCreateMetadataForm("kv_blank");
      fill("   ", "Ada");
      await act(async () => expect(await result.current.saveAsync()).toBe(false));
      expect(result.current.form.get(pair.key).status.message).toBe("Key is required");
      expect(await rng.metadata.list()).toEqual({});
    });

    it("should trim the key before it saves", async () => {
      const { rng, result, fill } = await renderCreateMetadataForm("kv_trim");
      fill("  operator  ", "Ada");
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect(await rng.metadata.list()).toEqual({ operator: "Ada" });
    });
  });

  describe("use cached fast-path", () => {
    it("resolves synchronously from the warm store without suspending", async () => {
      const rng = await createRange("cached_fastpath");

      await expectCachedRender(Ranger.use, wrapper, rng.key, "cached_fastpath");
    });
  });
});

describe("useLabels", () => {
  let wrapper: React.FC<PropsWithChildren>;
  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  const keysOf = (labels: label.Label[] | undefined) =>
    labels?.map(({ key }) => key).toSorted();

  it("should resolve the labels of a range and follow its label edits", async () => {
    const [first, second] = await client.labels.create([
      { name: `first ${id.create()}`, color: { type: "fixed", value: "#FF0000" } },
      { name: `second ${id.create()}`, color: { type: "fixed", value: "#00FF00" } },
    ]);
    const rng = await client.ranges.create({
      name: "labeled",
      timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      labels: [first.key],
    });
    const { result } = renderHook(() => Ranger.useLabels(rng.key), { wrapper });
    await waitFor(() => expect(keysOf(result.current)).toEqual([first.key]));
    await client.ranges.editLabels(rng.key, { added: [second.key] });
    await waitFor(() =>
      expect(keysOf(result.current)).toEqual([first.key, second.key].toSorted()),
    );
  });

  it("should show the new name of a label the range holds", async () => {
    const name = `original ${id.create()}`;
    const renamed = `renamed ${id.create()}`;
    const lbl = await client.labels.create({
      name,
      color: { type: "fixed", value: "#FF0000" },
    });
    const rng = await client.ranges.create({
      name: "labeled",
      timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      labels: [lbl.key],
    });
    const { result } = renderHook(() => Ranger.useLabels(rng.key), { wrapper });
    await waitFor(() => expect(result.current?.[0]?.name).toEqual(name));
    await client.labels.dispatch(
      lbl.key,
      label.set({ path: ["name"], value: renamed }),
    );
    await waitFor(() => expect(result.current?.[0]?.name).toEqual(renamed));
  });

  it("should answer a range with no labels with an empty list", async () => {
    const rng = await createRange("unlabeled");
    const { result } = renderHook(() => Ranger.useLabels(rng.key), { wrapper });
    await waitFor(() => expect(result.current).toEqual([]));
  });
});

describe("useForm", () => {
  const formClient = createTestClient();
  let wrapper: React.FC<PropsWithChildren>;
  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client: formClient });
    await waitForStreamLive(formClient.connection);
  });
  afterEach(() => {
    vi.restoreAllMocks();
  });

  const createRange = async (): Promise<ranger.Range> =>
    await client.ranges.create({
      name: "Hot fire",
      timeRange: TimeStamp.now().spanRange(TimeSpan.minutes(5)),
    });

  const renderForm = async (key: ranger.Key) =>
    await renderHookSuspended(() => Ranger.useForm({ query: { key } }), { wrapper });

  it("should show the cached range", async () => {
    const rng = await createRange();
    const { result } = await renderForm(rng.key);
    expect(result.current.form.value()).toEqual({
      name: "Hot fire",
      timeRange: rng.timeRange.string,
    });
  });

  it("should send an edit to the name as a path action", async () => {
    const rng = await createRange();
    const { result } = await renderForm(rng.key);
    const send = spyOnSend(formClient);
    act(() => result.current.form.set(path.name, "Cold flow"));
    expect(result.current.form.get(path.name).value).toBe("Cold flow");
    await act(async () => expect(await result.current.flush()).toBe(true));
    expect(dispatchesTo(send, "/range/dispatch", rng.key)).not.toHaveLength(0);
    expect((await createTestClient().ranges.retrieve(rng.key)).name).toBe("Cold flow");
  });

  it("should keep every nanosecond of the time range through an edit", async () => {
    // A float64 cannot hold these bounds to the nanosecond.
    const timeRange = TimeStamp.now()
      .add(TimeSpan.nanoseconds(1))
      .spanRange(TimeSpan.minutes(5));
    const rng = await client.ranges.create({ name: "Hot fire", timeRange });
    const { result } = await renderForm(rng.key);
    expect(result.current.form.value().timeRange).toEqual(timeRange.string);
    act(() => result.current.form.set(path.name, "Cold flow"));
    await act(async () => expect(await result.current.flush()).toBe(true));
    const stored = await createTestClient().ranges.retrieve(rng.key);
    expect(stored.timeRange.string).toEqual(timeRange.string);
  });

  it("should send an edit to the time range", async () => {
    const rng = await createRange();
    const { result } = await renderForm(rng.key);
    const next = rng.timeRange.start.spanRange(TimeSpan.minutes(10));
    act(() => result.current.form.set(path.timeRange, next.string));
    await act(async () => expect(await result.current.flush()).toBe(true));
    const stored = await createTestClient().ranges.retrieve(rng.key);
    expect(stored.timeRange.string).toEqual(next.string);
  });

  it("should hold a time range that ends before it starts", async () => {
    const rng = await createRange();
    const { result } = await renderForm(rng.key);
    const { start, end } = rng.timeRange.string;
    act(() => result.current.form.set(path.timeRange, { start: end, end: start }));
    await act(async () => expect(await result.current.flush()).toBe(false));
    const stored = await createTestClient().ranges.retrieve(rng.key);
    expect(stored.timeRange.string).toEqual(rng.timeRange.string);
  });

  it("should show a rename from another client and keep the time range", async () => {
    const rng = await createRange();
    const { result } = await renderForm(rng.key);
    const timeRange = result.current.form.get(path.timeRange).value;
    await act(async () => {
      await client.ranges.rename(rng.key, "Cold flow");
    });
    await waitFor(() => expect(result.current.form.value().name).toBe("Cold flow"));
    expect(result.current.form.get(path.timeRange).value).toBe(timeRange);
  });
});
