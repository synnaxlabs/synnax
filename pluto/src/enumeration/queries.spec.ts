// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { enumeration } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { Enumeration } from "@/enumeration";
import { Flux } from "@/flux";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const client = createTestClient();
const remote = createTestClient();

const createEnumeration = async (): Promise<enumeration.Enumeration> =>
  await remote.enumerations.create({
    name: `enumeration-${id.create()}`,
    entries: [
      { key: "off", value: 0, name: "Off" },
      { key: "on", value: 1, name: "On" },
    ],
  });

const renameRemotely = async (key: enumeration.Key, name: string): Promise<void> => {
  await remote.enumerations.retrieve(key);
  await remote.enumerations.dispatch(
    key,
    enumeration.set({ path: ["name"], value: name }),
  );
};

describe("queries", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    await remote.connect();
  });

  describe("useRetrieve", () => {
    it("should show an entry edit from another client", async () => {
      const created = await createEnumeration();
      const { result } = await renderHookSuspended(
        () => Enumeration.useRetrieve({ key: created.key }),
        { wrapper },
      );
      expect(result.current).toEqual(created);
      await act(async () => {
        await remote.enumerations.retrieve(created.key);
        await remote.enumerations.dispatch(
          created.key,
          enumeration.set({ path: ["entries", "on", "name"], value: "Running" }),
        );
      });
      await waitFor(() => expect(result.current.entries[1].name).toBe("Running"));
    });
  });

  describe("useRetrieveMultiple", () => {
    it("should show a rename from another client", async () => {
      const [a, b] = await Promise.all([createEnumeration(), createEnumeration()]);
      const { result } = await renderHookSuspended(
        () => Enumeration.useRetrieveMultiple({ keys: [a.key, b.key] }),
        { wrapper },
      );
      expect(result.current).toEqual([a, b]);
      const renamed = `Breaker ${id.create()}`;
      await act(async () => await renameRemotely(a.key, renamed));
      await waitFor(() =>
        expect(result.current.map((e) => e.name)).toEqual([renamed, b.name]),
      );
    });
  });

  describe("useResultList", () => {
    it("should list the matched enumerations and show a rename from another client", async () => {
      const [a, b] = await Promise.all([createEnumeration(), createEnumeration()]);
      const { result } = renderHook(
        () => Enumeration.useResultList({ where: { key: { in: [a.key, b.key] } } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toBe("success"));
      expect(result.current.data?.map((e) => e.key).sort()).toEqual(
        [a.key, b.key].sort(),
      );
      const renamed = `Breaker ${id.create()}`;
      await act(async () => await renameRemotely(a.key, renamed));
      await waitFor(() =>
        expect(result.current.data?.find((e) => e.key === a.key)?.name).toBe(renamed),
      );
    });
  });

  describe("list", () => {
    it("should show a rename from another client", async () => {
      const created = await createEnumeration();
      const { result } = renderHook(
        () =>
          Flux.useList((c) => c.enumerations, {
            name: "enumerations",
            query: { where: { key: { in: [created.key] } } },
          }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() => expect(result.current.data).toEqual([created.key]));
      const renamed = `Breaker ${id.create()}`;
      await act(async () => await renameRemotely(created.key, renamed));
      await waitFor(() =>
        expect(result.current.getItem(created.key)?.name).toBe(renamed),
      );
    });
  });

  describe("useResultBuiltins", () => {
    it("should return the shipped built-in enumerations", async () => {
      const { result } = renderHook(() => Enumeration.useResultBuiltins({}), {
        wrapper,
      });
      await waitFor(() => expect(result.current.variant).toBe("success"));
      expect(result.current.data?.map((e) => e.name)).toEqual([
        "Valve",
        "Normally open valve",
        "Pump",
        "Switch",
        "Light",
        "Line contents",
      ]);
    });
  });

  describe("useResult", () => {
    it("should return empty uses of an unused enumeration", async () => {
      const created = await createEnumeration();
      const { result } = renderHook(
        () => Enumeration.useResult({ key: created.key, includeUses: true }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toBe("success"));
      expect(result.current.data?.uses).toEqual([]);
    });
  });

  describe("useCreateForm", () => {
    const renderCreateForm = (name: string) => {
      const entries = [{ key: "off", value: 0, name: "Off", abnormal: false }];
      const { result } = renderHook(
        () =>
          Enumeration.useCreateForm({
            query: null,
            initialValues: { name: "", entries },
          }),
        { wrapper },
      );
      act(() => result.current.form.set(Enumeration.createFormPath.name, name));
      return result;
    };

    it("should create an enumeration with the trimmed name", async () => {
      const name = `created-${id.create()}`;
      const result = renderCreateForm(` ${name} `);
      await act(async () => {
        expect(await result.current.saveAsync()).toBe(true);
      });
      const stored = await createTestClient().enumerations.retrieve(name);
      expect(stored.key).toBe(result.current.form.value().key);
      expect(stored.entries.map((e) => e.name)).toEqual(["Off"]);
    });

    it("should create nothing for a name that another enumeration has", async () => {
      const existing = await createEnumeration();
      const result = renderCreateForm(existing.name);
      await act(async () => {
        expect(await result.current.saveAsync()).toBe(false);
      });
      const found = await createTestClient().enumerations.retrieve({
        where: { name: { eq: existing.name } },
      });
      expect(found.map(({ key }) => key)).toEqual([existing.key]);
    });

    it("should refuse a name of only spaces", () => {
      const result = renderCreateForm("  ");
      act(() => {
        expect(result.current.form.validate()).toBe(false);
      });
      expect(
        result.current.form.get(Enumeration.createFormPath.name).status.message,
      ).toBe("Name is required");
    });
  });

  describe("useRename", () => {
    it("should rename an enumeration", async () => {
      const created = await createEnumeration();
      const { result } = renderHook(Enumeration.useRename, { wrapper });
      const renamed = `Breaker ${id.create()}`;
      await act(async () => {
        await result.current.updateAsync({ key: created.key, name: renamed });
      });
      expect(result.current.variant).toEqual("success");
      const stored = await createTestClient().enumerations.retrieve(created.key);
      expect(stored.name).toBe(renamed);
    });

    it("should fail for an empty name", async () => {
      const created = await createEnumeration();
      const { result } = renderHook(Enumeration.useRename, { wrapper });
      await act(async () => {
        expect(await result.current.updateAsync({ key: created.key, name: "" })).toBe(
          false,
        );
      });
      expect(result.current.variant).toEqual("error");
    });
  });

  describe("useDelete", () => {
    it("should delete an enumeration", async () => {
      const created = await createEnumeration();
      const { result } = renderHook(Enumeration.useDelete, { wrapper });
      await act(async () => {
        await result.current.updateAsync(created.key);
      });
      expect(result.current.variant).toEqual("success");
      await expect(
        createTestClient().enumerations.retrieve(created.key),
      ).rejects.toThrow();
    });
  });

  describe("useReplace", () => {
    it("should delete the replaced enumeration and keep the other", async () => {
      const [from, to] = await Promise.all([createEnumeration(), createEnumeration()]);
      const { result } = renderHook(Enumeration.useReplace, { wrapper });
      await act(async () => {
        await result.current.updateAsync({ from: from.key, to: to.key });
      });
      expect(result.current.variant).toEqual("success");
      const other = createTestClient();
      await expect(other.enumerations.retrieve(from.key)).rejects.toThrow();
      expect((await other.enumerations.retrieve(to.key)).key).toEqual(to.key);
    });
  });

  describe("useForm", () => {
    it("should send an entry rename", async () => {
      const created = await createEnumeration();
      const { result } = await renderHookSuspended(
        () => Enumeration.useForm({ query: { key: created.key } }),
        { wrapper },
      );
      act(() =>
        result.current.form.set(Enumeration.formPath.entries.on.name, "Closed"),
      );
      await act(async () => expect(await result.current.flush()).toBe(true));
      const stored = await createTestClient().enumerations.retrieve(created.key);
      expect(stored.entries.map((e) => e.name)).toEqual(["Off", "Closed"]);
    });

    it("should insert, move, and remove entries", async () => {
      const created = await createEnumeration();
      const { result } = await renderHookSuspended(
        () => Enumeration.useForm({ query: { key: created.key } }),
        { wrapper },
      );
      const { entries } = Enumeration.formPath;
      act(() =>
        result.current.form.insert(
          entries,
          { key: "tripped", value: 2, name: "Tripped", abnormal: true },
          "on",
        ),
      );
      act(() => result.current.form.move(entries, "on"));
      act(() => result.current.form.remove(entries.off));
      await act(async () => expect(await result.current.flush()).toBe(true));
      const stored = await createTestClient().enumerations.retrieve(created.key);
      expect(stored.entries.map((e) => e.key)).toEqual(["on", "tripped"]);
      expect(stored.entries[1].abnormal).toBe(true);
    });
  });
});
