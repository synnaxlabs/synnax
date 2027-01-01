// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type actions,
  query,
  status,
  type Synnax,
  task,
  ValidationError,
} from "@synnaxlabs/client";
import { PushStreamer } from "@synnaxlabs/client/testutil";
import type { UnaryClient } from "@synnaxlabs/freighter";
import { deep, type patch } from "@synnaxlabs/x";
import { act, renderHook } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import * as z from "zod";

import { Flux } from "@/flux";
import { createSynnaxWrapper } from "@/testutil";

const band = z.object({ label: z.string() });
const schema = z.object({
  name: z.string(),
  config: z.object({ source: z.union([z.string(), z.object({ band })]) }),
});
const path = deep.path<{
  name: string;
  config: { source: { band: z.infer<typeof band> } };
}>();
const field = path.config.source.band;

describe("a document field that lost its parent", () => {
  it.each([
    "scalar",
    "nested",
    "same",
    "raw parent",
    "restored parent",
    "whole form",
    "scalar batch",
    "restored batch",
  ])("reports the failed edit once for %s", async (mode) => {
    const cache = new query.Cache({ openStreamer: async () => new PushStreamer() });
    onTestFinished(async () => await cache.close());
    const held = Promise.withResolvers<void>();
    const refusal = new ValidationError("cannot create source");
    const sent: task.Action[][] = [];
    const unary: UnaryClient = {
      use() {},
      send: async (route, req, _request, response) => {
        expect(route).toBe("/task/dispatch");
        sent.push(task.dispatchReqZ.parse(req).actions);
        if (sent.length === 1) {
          await held.promise;
          throw refusal;
        }
        return response.parse({ actions: [] });
      },
    };
    const statuses = new status.Client({ unary, cache });
    const client = { statuses } as Synnax;
    const tasks = new task.Client({
      unary,
      cache,
      channels: cache.createTable({ name: "channels" }),
      groups: cache.createTable({ name: "folders" }),
      statuses,
      framer: client,
      lookUpChannels: async (lookups) => await client.channels.lookUp(lookups),
    });
    await cache.ensureStreaming();
    const initial = new task.Task(
      task.payloadZ().parse({
        name: "Read",
        type: "read",
        config: { source: "raw" },
      }),
    );
    const { key } = initial;
    tasks.store.set(key, initial);
    const log = vi.fn();
    const wrapper = createSynnaxWrapper({ client, log });
    const preprocess = vi.fn<actions.Preprocess<task.Task, patch.Action>>(
      (_, added) => added,
    );
    const useForm = Flux.createDocumentForm<task.Key, task.Task, typeof schema>({
      name: "task",
      schema,
      domain: () => tasks,
      useEnsure: () => {},
      toValues: ({ name, config }) => schema.parse({ name, config }),
      preprocess,
    });
    const { result, unmount } = renderHook(() => useForm({ query: { key } }), {
      wrapper,
    });
    const create = (label: string) =>
      tasks.dispatch(
        key,
        task.set({
          path: ["config", "source"],
          value: { band: { label } },
        }),
      );
    const restored = !mode.startsWith("scalar") && mode !== "raw parent";
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const rejected = expect(create("created")).rejects.toBe(refusal);
    act(() => {
      result.current.form.set(field, { label: "staged" });
      result.current.form.set(path.name, "Other");
    });
    expect(tasks.store.get(key)?.config.source).toEqual({
      band: { label: "staged" },
    });
    await act(async () => {
      held.resolve();
      await rejected;
      if (restored) await create("restored");
      await vi.advanceTimersByTimeAsync(199);
    });
    const prior = tasks.store.get(key)?.config.source;
    const count = sent.length;
    const name = mode === "whole form" ? "Updated" : "Other";
    preprocess.mockClear();
    act(() => {
      const source = { band: { label: "lost" } };
      if (mode.endsWith("batch"))
        result.current.form.batch(() => {
          result.current.form.set(field.label, "lost");
          result.current.form.set(field.label, "also lost");
        });
      else if (mode === "whole form")
        result.current.form.set(path, { name, config: { source } });
      else if (mode === "raw parent" || mode === "restored parent")
        result.current.form.set(path.config.source, source);
      else if (mode === "same") result.current.form.set(field, source.band);
      else result.current.form.set(field.label, "lost");
    });
    if (mode !== "whole form") expect(preprocess).not.toHaveBeenCalled();
    expect(sent).toHaveLength(count);
    await act(async () => await vi.advanceTimersByTimeAsync(1));
    expect(log).toHaveBeenCalledExactlyOnceWith(
      expect.stringContaining("[config, source]"),
    );
    expect(tasks.store.get(key)?.config.source).toEqual(prior);
    await act(async () => expect(await result.current.flush()).toBe(true));
    expect(sent.slice(count)).toEqual([[task.set({ path: ["name"], value: name })]]);
    await act(async () => {
      if (!restored) await create("restored");
      result.current.form.set(field.label, "fresh");
      expect(await result.current.flush()).toBe(true);
    });
    expect(tasks.store.get(key)?.config.source).toEqual({ band: { label: "fresh" } });
    expect(sent).toHaveLength(count + (restored ? 2 : 3));
    expect(sent.at(-1)).toEqual([
      task.set({ path: ["config", "source", "band", "label"], value: "fresh" }),
    ]);
    unmount();
    expect(log).toHaveBeenCalledTimes(1);
  });
});
