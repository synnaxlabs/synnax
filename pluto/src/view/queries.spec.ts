// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, NotFoundError, view } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
  failRequests,
  holdRequests,
  holdResponses,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { Timeout, Unreachable } from "@synnaxlabs/freighter";
import { Status } from "@synnaxlabs/lyra/status";
import { color, DataType, deep, uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { Flux } from "@/flux";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";
import { View } from "@/view";

const path = View.formPath;

const client = createTestClient();
const label = uuid.create();

describe("View queries", () => {
  let controller: AbortController;
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    controller = new AbortController();
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  describe("list", () => {
    it("should list the views of a type", async () => {
      const prefix = uuid.create();
      const [range, status] = await client.views.create([
        { name: `${prefix}-range`, type: "range" },
        { name: `${prefix}-status`, type: "status" },
      ]);
      const { result } = renderHook(
        () =>
          Flux.useList((c) => c.views, {
            name: "views",
            query: {
              where: { name: { in: [range.name, status.name] }, type: { eq: "range" } },
            },
          }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() => {
        expect(result.current.variant).toEqual("success");
        expect(result.current.data).toEqual([range.key]);
      });
    });
  });
  describe("useResult", () => {
    it("should follow a field that another client sets", async () => {
      const created = await client.views.create({
        name: "sorted-view",
        type: "range",
        sort: "newest",
      });
      const { result } = renderHook(() => View.useResult({ key: created.key }), {
        wrapper,
      });
      await waitFor(() =>
        expect(result.current.data).toMatchObject({ sort: "newest" }),
      );
      const remote = createTestClient();
      await remote.views.retrieve(created.key);
      await remote.views.dispatch(
        created.key,
        view.set({ path: ["sort"], value: "name" }),
      );
      await waitFor(() => expect(result.current.data).toMatchObject({ sort: "name" }));
    });
  });

  describe("useDelete", () => {
    it("should delete a single view", async () => {
      const view = await client.views.create({
        name: "delete-single",
        type: "range",
      });
      const { result } = renderHook(() => View.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync(view.key);
      });
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      await expect(client.views.retrieve(view.key)).rejects.toThrow(NotFoundError);
    });
    it("should delete multiple views", async () => {
      const [view1, view2] = await client.views.create([
        { name: "delete-multi-1", type: "range" },
        { name: "delete-multi-2", type: "status" },
      ]);
      const { result } = renderHook(() => View.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync([view1.key, view2.key]);
      });
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      await expect(client.views.retrieve(view1.key)).rejects.toThrow(NotFoundError);
      await expect(client.views.retrieve(view2.key)).rejects.toThrow(NotFoundError);
    });
  });
  describe("useForm", () => {
    it("should create a new view", async () => {
      const { result } = renderHook(() => View.useForm({ query: null }), { wrapper });
      act(() => {
        result.current.form.set(path.name, "new-view");
        result.current.form.set(path.where, { labels: [label] });
        result.current.save({ signal: controller.signal });
      });
      await waitFor(() => {
        expect(result.current.form.value()).toMatchObject({
          name: "new-view",
          type: "range",
          where: { labels: [label] },
        });
        expect(result.current.form.value().key).toBeDefined();
        expect(result.current.form.value().key).not.toEqual("");
      });
    });
    it("should retrieve and edit an existing view", async () => {
      const view = await client.views.create({
        name: "existing-view",
        type: "status",
        where: { variant: { in: ["error"] } },
      });
      const { result } = renderHook(() => View.useForm({ query: { key: view.key } }), {
        wrapper,
      });
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      expect(result.current.form.value()).toEqual(view);
      act(() => {
        result.current.form.set(path.name, "edited-view");
        result.current.form.set(
          deep.present(deep.variant(path, "type", "status").where).variant,
          {
            in: ["warning"],
          },
        );
        result.current.save({ signal: controller.signal });
      });
      await waitFor(async () => {
        expect(result.current.form.value()).toMatchObject({
          name: "edited-view",
          where: { variant: { in: ["warning"] } },
        });
        expect(await client.views.retrieve(view.key)).toEqual({
          ...view,
          name: "edited-view",
          where: { variant: { in: ["warning"] } },
        });
      });
    });
    it("should save the icon, color, sort, and layout of a range view", async () => {
      const view = await client.views.create({ name: "styled-view", type: "range" });
      const { result } = renderHook(() => View.useForm({ query: { key: view.key } }), {
        wrapper,
      });
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      const range = deep.variant(path, "type", "range");
      act(() => {
        result.current.form.set(path.icon, "star");
        result.current.form.set(path.color, color.construct("#ff0000"));
        result.current.form.set(range.sort, "oldest");
        result.current.form.set(range.layout, "timeline");
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect(await createTestClient().views.retrieve(view.key)).toEqual({
        ...view,
        icon: "star",
        color: color.construct("#ff0000"),
        sort: "oldest",
        layout: "timeline",
      });
    });
    it("should save the icon and color of a status view", async () => {
      const view = await client.views.create({ name: "styled-view", type: "status" });
      const { result } = renderHook(() => View.useForm({ query: { key: view.key } }), {
        wrapper,
      });
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      act(() => {
        result.current.form.set(path.icon, "bell");
        result.current.form.set(path.color, color.construct("#00ff00"));
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect(await createTestClient().views.retrieve(view.key)).toEqual({
        ...view,
        icon: "bell",
        color: color.construct("#00ff00"),
      });
    });
    it("should save the where and layout of a channel view", async () => {
      const view = await client.views.create({ name: "channel-view", type: "channel" });
      const { result } = renderHook(() => View.useForm({ query: { key: view.key } }), {
        wrapper,
      });
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      const channels = deep.variant(path, "type", "channel");
      const where = {
        dataType: { in: [DataType.FLOAT32] },
        name: { startsWith: "ox_", caseInsensitive: false },
      };
      act(() => {
        result.current.form.set(channels.where, where);
        result.current.form.set(channels.layout, "list");
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect(await createTestClient().views.retrieve(view.key)).toEqual({
        ...view,
        where,
        layout: "list",
      });
    });
    it("should save a removal that the Core broadcasts before its reply times out", async () => {
      const initial = await client.views.create({
        name: "channel-view",
        type: "channel",
        where: { dataType: { eq: DataType.UINT8 } },
      });
      const { key } = initial;
      const { result } = renderHook(
        () => View.useForm({ query: { key }, autoSave: true }),
        { wrapper },
      );
      await waitForStreamLive(client.connection);
      const remote = createTestClient();
      await remote.views.retrieve(key);
      const later = { dataType: { eq: DataType.FLOAT64 } };
      const held = holdResponses(client, "/view/dispatch");
      const fields = deep.variant(path, "type", "channel");
      act(() => result.current.form.set(fields.where, undefined));
      const saving = result.current.saveAsync();
      await held.responded;
      await remote.views.dispatch(
        key,
        actions.diffFields(View.formSchema, initial, { ...initial, where: later }, [
          "where",
        ]),
      );
      await waitFor(() =>
        expect(client.views.watch(key).getCached()).toMatchObject({ where: later }),
      );
      await act(async () => {
        held.release(new Timeout("lost reply"));
        expect(await saving).toBe(true);
      });
      expect(result.current.variant).toBe("success");
      expect(result.current.form.value().where).toEqual(later);
      await remote.views.dispatch(key, view.set({ path: ["layout"], value: "list" }));
      await waitFor(() =>
        expect(result.current.form.value()).toMatchObject({
          layout: "list",
          where: later,
        }),
      );
      expect(held.sent()).toBe(1);
      expect(await createTestClient().views.retrieve(key)).toMatchObject({
        layout: "list",
        where: later,
      });
    });

    it("should allow a fresh save after a failed delete restores the view", async () => {
      const initial = await client.views.create({ name: "before", type: "channel" });
      const { key } = initial;
      const { result } = renderHook(
        () => View.useForm({ query: { key }, autoSave: true }),
        { wrapper },
      );
      await waitForStreamLive(client.connection);
      const error = new Unreachable();
      failRequests(client, "/view/delete", error);
      const stale = result.current.saveAsync;
      act(() => result.current.form.set(path.name, "discarded"));
      await act(async () => {
        await expect(client.views.delete(key)).rejects.toBe(error);
      });
      expect.soft(result.current.form.value()).toEqual(initial);
      act(() => result.current.form.set(path.name, "after"));
      await act(async () => {
        expect.soft(await stale()).toBe(false);
        expect.soft(await result.current.saveAsync()).toBe(true);
      });
      expect(await createTestClient().views.retrieve(key)).toEqual({
        ...initial,
        name: "after",
      });
    });

    it("should update the form when the view is updated externally", async () => {
      const existing = await client.views.create({
        name: "existing-view",
        type: "range",
      });
      const { result } = renderHook(
        () => View.useForm({ query: { key: existing.key } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      expect(result.current.form.value()).toEqual(existing);
      await client.views.dispatch(existing.key, [
        view.set({ path: ["name"], value: "edited-view" }),
        view.set({ path: ["where"], value: { labels: [label] } }),
      ]);
      await waitFor(() => {
        expect(result.current.form.value()).toMatchObject({
          name: "edited-view",
          where: { labels: [label] },
        });
      });
    });
    it("should save a name back after another client changes it", async () => {
      const view = await client.views.create({ name: "existing-view", type: "range" });
      const { result } = renderHook(() => View.useForm({ query: { key: view.key } }), {
        wrapper,
      });
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      await createTestClient().views.rename(view.key, "remote-view");
      await waitFor(() =>
        expect(result.current.form.value().name).toEqual("remote-view"),
      );
      act(() => result.current.form.set(path.name, "existing-view"));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const stored = await createTestClient().views.retrieve(view.key);
      expect(stored.name).toEqual("existing-view");
    });
    it("should keep typed values and show the error on a refused save", async () => {
      const view = await client.views.create({ name: "refused-view", type: "range" });
      const viewer = await createTestClientWithRole(client, "Viewer");
      const { result } = await renderHookSuspended(
        () => View.useForm({ query: { key: view.key } }),
        { wrapper: await createAsyncSynnaxWrapper({ client: viewer }) },
      );
      act(() => result.current.form.set(path.name, "typed-view"));
      await act(async () => expect(await result.current.saveAsync()).toBe(false));
      expect(result.current.variant).toEqual("error");
      expect(result.current.form.value().name).toEqual("typed-view");
    });
    it("should refuse a name made only of spaces", async () => {
      const { result } = renderHook(() => View.useForm({ query: null }), { wrapper });
      act(() => result.current.form.set(path.name, "   "));
      await act(async () => expect(await result.current.saveAsync()).toBe(false));
      const { status } = result.current.form.get(path.name);
      expect(status.variant).toEqual("error");
      expect(status.message).toEqual("Name is required");
    });
    it("should trim the name of a new view before it saves", async () => {
      const { result } = renderHook(() => View.useForm({ query: null }), { wrapper });
      act(() => result.current.form.set(path.name, "  trimmed-view  "));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const { key } = result.current.form.value();
      if (key == null) throw new Error("the view has no key");
      const stored = await createTestClient().views.retrieve(key);
      expect(stored.name).toEqual("trimmed-view");
    });
    it("should trim the name of an existing view before it saves", async () => {
      const view = await client.views.create({ name: "existing-view", type: "range" });
      const { result } = renderHook(() => View.useForm({ query: { key: view.key } }), {
        wrapper,
      });
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      act(() => result.current.form.set(path.name, "  renamed-view  "));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const stored = await createTestClient().views.retrieve(view.key);
      expect(stored.name).toEqual("renamed-view");
    });
    it("should save a view it starts from without a query", async () => {
      const view = await client.views.create({ name: "existing-view", type: "range" });
      const { result } = renderHook(
        () => View.useForm({ query: null, initialValues: view }),
        { wrapper },
      );
      act(() => result.current.form.set(path.where, { labels: [label] }));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const stored = await createTestClient().views.retrieve(view.key);
      expect(stored).toEqual({ ...view, where: { labels: [label] } });
    });
    it("should say update when the Core refuses a view it starts from without a query", async () => {
      const view = await client.views.create({ name: "existing-view", type: "range" });
      const viewer = await createTestClientWithRole(client, "Viewer");
      const { result } = renderHook(
        () => ({
          ...View.useForm({ query: null, initialValues: view }),
          notifications: Status.useNotifications().statuses,
        }),
        { wrapper: await createAsyncSynnaxWrapper({ client: viewer }) },
      );
      act(() => result.current.form.set(path.where, { labels: [label] }));
      await act(async () => expect(await result.current.saveAsync()).toBe(false));
      await waitFor(() =>
        expect(result.current.notifications).toMatchObject([
          { message: "Failed to update view" },
        ]),
      );
    });
  });
  describe("useRename", () => {
    it("should rename a view", async () => {
      const view = await client.views.create({
        name: "existing-view",
        type: "range",
      });
      const { result } = renderHook(() => View.useRename(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key: view.key, name: "renamed-view" });
      });
      const retrieved = await client.views.retrieve(view.key);
      expect(retrieved.name).toEqual("renamed-view");
    });
  });
  describe("useSetFields", () => {
    it("should set the icon and color of a view", async () => {
      const created = await client.views.create({ name: "styled-view", type: "range" });
      const { result } = renderHook(() => View.useSetFields(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({
          key: created.key,
          actions: [
            view.set({ path: ["icon"], value: "Range" }),
            view.set({ path: ["color"], value: "#FF0000" }),
          ],
        });
      });
      const retrieved = await createTestClient().views.retrieve(created.key);
      expect(retrieved.icon).toEqual("Range");
      expect(retrieved.color).toEqual(color.construct("#FF0000"));
    });

    it("should store an edit that shares a batch with a refused edit", async () => {
      const writer = createTestClient();
      const created = await writer.views.create({
        name: "batched-view",
        type: "range",
      });
      // Holds the first dispatch, so the next edits queue as one batch behind it.
      let dispatches = 0;
      const hold = holdRequests(
        writer,
        (target) => target === "/view/dispatch" && dispatches++ === 0,
      );
      const { result } = renderHook(
        () => ({
          layout: View.useSetFields(),
          filter: View.useSetFields(),
          icon: View.useSetFields(),
        }),
        { wrapper: await createAsyncSynnaxWrapper({ client: writer }) },
      );
      let saved: boolean[] = [];
      await act(async () => {
        const layout = result.current.layout.updateAsync({
          key: created.key,
          actions: [view.set({ path: ["layout"], value: "timeline" })],
        });
        await expect.poll(hold.sent).toBe(1);
        const filter = result.current.filter.updateAsync({
          key: created.key,
          actions: [view.set({ path: ["where"], value: { name: { regex: "(" } } })],
        });
        const icon = result.current.icon.updateAsync({
          key: created.key,
          actions: [view.set({ path: ["icon"], value: "Range" })],
        });
        hold.release();
        saved = await Promise.all([layout, filter, icon]);
      });
      expect(saved).toEqual([true, false, true]);
      expect(await createTestClient().views.retrieve(created.key)).toMatchObject({
        icon: "Range",
        layout: "timeline",
      });
    });
  });
});
