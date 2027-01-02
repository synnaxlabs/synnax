// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { act, renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Form } from "@/form";
import { createLocalStore } from "@/form/testutil";

const schema = z.object({
  name: z.string(),
  config: z.object({
    rate: z.number(),
    channels: z.object({ key: z.string(), port: z.number() }).array(),
    tags: z.string().array(),
    note: z.string().optional(),
  }),
});

type Values = z.infer<typeof schema>;

const path = deep.path<Values>();

const createValues = (): Values => ({
  name: "task",
  config: {
    rate: 10,
    channels: [
      { key: "a", port: 1 },
      { key: "b", port: 2 },
    ],
    tags: ["x"],
  },
});

const renderForm = (values: Values = createValues()) => {
  const store = createLocalStore(values);
  const set = vi.spyOn(store, "set");
  const remove = vi.spyOn(store, "remove");
  const onChange = vi.fn();
  store.onChange(onChange);
  const { result } = renderHook(() => Form.use({ store, schema }));
  return { form: result.current, set, remove, onChange };
};

describe("setChanged", () => {
  it("should set only the leaves that differ", () => {
    const { form, set } = renderForm();
    const next = createValues().config;
    next.rate = 20;
    mustAt(next.channels, 1).port = 3;
    act(() => Form.setChanged(form, path.config, createValues().config, next));
    expect(set.mock.calls).toEqual([
      ["config.rate", 20],
      ["config.channels.b.port", 3],
    ]);
    expect(form.value().config).toEqual(next);
  });

  it("should keep a form value that changed after the base", () => {
    const { form, set } = renderForm();
    const base = form.value().config;
    act(() => form.set(path.config.rate, 30));
    set.mockClear();
    const next = createValues().config;
    mustAt(next.channels, 0).port = 4;
    act(() => Form.setChanged(form, path.config, base, next));
    expect(set.mock.calls).toEqual([["config.channels.a.port", 4]]);
    expect(form.value().config.rate).toBe(30);
  });

  it("should write nothing for an equal value", () => {
    const { form, set, onChange } = renderForm();
    act(() =>
      Form.setChanged(form, path.config, createValues().config, createValues().config),
    );
    expect(set).not.toHaveBeenCalled();
    expect(onChange).not.toHaveBeenCalled();
  });

  it("should set a keyed list whole when its keys change", () => {
    const { form, set } = renderForm();
    const channels = [{ key: "b", port: 2 }];
    act(() =>
      Form.setChanged(
        form,
        path.config.channels,
        createValues().config.channels,
        channels,
      ),
    );
    expect(set.mock.calls).toEqual([["config.channels", channels]]);
  });

  it("should set only the field that next adds to an object", () => {
    const { form, set } = renderForm();
    const next = { ...createValues().config, note: "added" };
    act(() => Form.setChanged(form, path.config, createValues().config, next));
    expect(set.mock.calls).toEqual([["config.note", "added"]]);
  });

  it("should remove the field that next drops from an object", () => {
    const base = { ...createValues().config, note: "old" };
    const { form, set, remove } = renderForm({ ...createValues(), config: base });
    act(() => Form.setChanged(form, path.config, base, createValues().config));
    expect(set).not.toHaveBeenCalled();
    expect(remove.mock.calls).toEqual([["config.note"]]);
    expect(form.value().config).not.toHaveProperty("note");
  });

  it("should keep a later form edit when next adds a field", () => {
    const { form } = renderForm();
    const base = form.value().config;
    act(() => form.set(path.config.rate, 30));
    act(() => Form.setChanged(form, path.config, base, { ...base, note: "added" }));
    expect(form.value().config).toEqual({ ...base, rate: 30, note: "added" });
  });

  it("should set the entry with a key that reads as the index of another", () => {
    const values = createValues();
    values.config.channels = [
      { key: "1", port: 1 },
      { key: "0", port: 2 },
    ];
    const { form, set } = renderForm(values);
    const base = form.value().config.channels;
    const next = [
      { key: "1", port: 5 },
      { key: "0", port: 2 },
    ];
    act(() => Form.setChanged(form, path.config.channels, base, next));
    expect(set.mock.calls).toEqual([["config.channels.0.port", 5]]);
    expect(form.value().config.channels).toEqual(next);
  });

  it("should write nothing to an entry that the form no longer holds", () => {
    const { form, set } = renderForm();
    const base = form.value().config.channels;
    act(() => form.remove(path.config.channels.b));
    set.mockClear();
    const next = [
      { key: "a", port: 1 },
      { key: "b", port: 9 },
    ];
    act(() => Form.setChanged(form, path.config.channels, base, next));
    expect(set).not.toHaveBeenCalled();
    expect(form.value().config.channels).toEqual([{ key: "a", port: 1 }]);
  });

  it("should write nothing to a removed entry with a key that reads as an index", () => {
    const values = createValues();
    values.config.channels = [
      { key: "0", port: 1 },
      { key: "1", port: 2 },
    ];
    const { form, set } = renderForm(values);
    const base = form.value().config.channels;
    act(() => form.remove(path.config.channels[0]));
    set.mockClear();
    const next = [
      { key: "0", port: 9 },
      { key: "1", port: 2 },
    ];
    act(() => Form.setChanged(form, path.config.channels, base, next));
    expect(set).not.toHaveBeenCalled();
    expect(form.value().config.channels).toEqual([{ key: "1", port: 2 }]);
  });

  it("should set an object whole when its type changes", () => {
    const { form, set, remove } = renderForm();
    const command = { type: "channel", channel: 7 };
    act(() =>
      Form.setChanged(
        form,
        deep.target("config.command"),
        { type: "create", name: "a_cmd" },
        command,
      ),
    );
    expect(set.mock.calls).toEqual([["config.command", command]]);
    expect(remove).not.toHaveBeenCalled();
  });

  it("should set only the fields that differ when the type is the same", () => {
    const { form, set } = renderForm();
    act(() =>
      Form.setChanged(
        form,
        deep.target("config.command"),
        { type: "channel", channel: 7 },
        { type: "channel", channel: 8 },
      ),
    );
    expect(set.mock.calls).toEqual([["config.command.channel", 8]]);
  });

  it("should set a list without keys whole", () => {
    const { form, set } = renderForm();
    act(() => Form.setChanged(form, path.config.tags, ["x"], ["x", "y"]));
    expect(set.mock.calls).toEqual([["config.tags", ["x", "y"]]]);
  });

  it("should make every write in one change", () => {
    const { form, onChange } = renderForm();
    act(() =>
      Form.setChanged(form, path, createValues(), {
        ...createValues(),
        name: "renamed",
        config: { ...createValues().config, rate: 20 },
      }),
    );
    expect(onChange).toHaveBeenCalledTimes(1);
    expect(form.value().name).toBe("renamed");
    expect(form.value().config.rate).toBe(20);
  });
});
