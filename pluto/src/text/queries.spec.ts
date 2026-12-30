// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, NotFoundError, text } from "@synnaxlabs/client";
import { createTestClient, waitForStreamLive } from "@synnaxlabs/client/testutil";
import { color as xcolor } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";
import { Text } from "@/text";

const client = createTestClient();
const remote = createTestClient();

const RED: color.Ref = { type: "fixed", value: xcolor.construct("#FF0000") };

const createStyle = async (style: Partial<text.New> = {}): Promise<text.Style> =>
  await remote.textStyles.create({
    name: uniqueName("style"),
    size: 20,
    weight: 600,
    ...style,
  });

/** Reads the style from the Core, past every cache. */
const readStored = async (key: text.Key): Promise<text.Style> =>
  await createTestClient().textStyles.retrieve(key);

describe("queries", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    await waitForStreamLive(client.connection);
    await remote.connect();
  });

  describe("useResultList", () => {
    it("should follow a style that another client creates, edits, and deletes", async () => {
      const { result } = renderHook(() => Text.useResultList({}), { wrapper });
      await waitFor(() => expect(result.current.variant).toBe("success"));
      const style = await createStyle();
      const listed = (): text.Style | undefined =>
        result.current.data?.find((s) => s.key === style.key);
      await waitFor(() => expect(listed()?.size).toBe(20));
      await remote.textStyles.dispatch(
        style.key,
        text.set({ path: ["size"], value: 32 }),
      );
      await waitFor(() => expect(listed()?.size).toBe(32));
      await remote.textStyles.delete(style.key);
      await waitFor(() => expect(listed()).toBeUndefined());
    });
  });

  describe("useCreateForm", () => {
    it("should create a style from the values of the form", async () => {
      const { result } = renderHook(() => Text.useCreateForm({ query: null }), {
        wrapper,
      });
      const name = uniqueName("style");
      act(() => {
        result.current.form.set(Text.createFormPath.name, name);
        result.current.form.set(Text.createFormPath.size, 48);
        result.current.form.set(Text.createFormPath.weight, 700);
      });
      await act(async () => {
        await result.current.saveAsync();
      });
      const created = (await remote.textStyles.retrieve({})).find(
        (s) => s.name === name,
      );
      expect(created).toMatchObject({ size: 48, weight: 700 });
    });

    it("should create a style without the spaces at the ends of its name", async () => {
      const { result } = renderHook(() => Text.useCreateForm({ query: null }), {
        wrapper,
      });
      const name = uniqueName("style");
      act(() => result.current.form.set(Text.createFormPath.name, ` ${name} `));
      await act(async () => {
        await result.current.saveAsync();
      });
      const created = await remote.textStyles.retrieve({});
      expect(created.map((s) => s.name)).toContain(name);
    });

    it("should refuse a blank name", async () => {
      const { result } = renderHook(() => Text.useCreateForm({ query: null }), {
        wrapper,
      });
      act(() => result.current.form.set(Text.createFormPath.name, "  "));
      await act(async () => {
        await result.current.saveAsync();
      });
      expect(result.current.form.get(Text.createFormPath.name).status).toMatchObject({
        variant: "error",
        message: "Name is required",
      });
    });
  });

  describe("useForm", () => {
    it("should save an edit at once, and keep the fields that it does not touch", async () => {
      const style = await createStyle({ color: RED });
      const { result } = await renderHookSuspended(
        () => Text.useForm({ query: { key: style.key } }),
        { wrapper },
      );
      act(() => result.current.form.set(Text.formPath.size, 36));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(await readStored(style.key)).toEqual({ ...style, size: 36 });
    });

    it("should refuse a blank name, and keep the stored one", async () => {
      const style = await createStyle();
      const { result } = await renderHookSuspended(
        () => Text.useForm({ query: { key: style.key } }),
        { wrapper },
      );
      act(() => result.current.form.set(Text.formPath.name, "  "));
      await act(async () => expect(await result.current.flush()).toBe(false));
      expect(result.current.form.get(Text.formPath.name).status).toMatchObject({
        variant: "error",
        message: "Name is required",
      });
      expect((await readStored(style.key)).name).toBe(style.name);
    });
  });

  describe("useDelete", () => {
    it("should delete a style and leave its tombstone", async () => {
      const style = await createStyle();
      const { result } = renderHook(
        () => ({
          remove: Text.useDelete(),
          tombstone: Text.useTombstone({ key: style.key }),
        }),
        { wrapper },
      );
      await client.textStyles.retrieve(style.key);
      expect(result.current.tombstone).toBeNull();
      await act(async () => {
        await result.current.remove.updateAsync(style.key);
      });
      await waitFor(() => expect(result.current.tombstone).not.toBeNull());
      await expect(readStored(style.key)).rejects.toThrow(NotFoundError);
    });
  });
});
