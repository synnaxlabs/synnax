// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, scale } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id, TimeStamp } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { Flux } from "@/flux";
import { Scale } from "@/scale";
import {
  createAsyncSynnaxWrapper,
  createSynnaxWrapper,
  renderHookSuspended,
} from "@/testutil";

const client = createTestClient();
const remote = createTestClient();

const PRESSURE: scale.New["curve"] = {
  type: "map",
  raw: { lower: 0.5, upper: 4.5 },
  scaled: { lower: 0, upper: 500 },
};

const createScale = async (extra: Partial<scale.New> = {}): Promise<scale.Scale> =>
  await remote.scales.create({
    name: `scale-${id.create()}`,
    rawUnit: "V",
    scaledUnit: "psi",
    curve: PRESSURE,
    ...extra,
  });

const renameRemotely = async (key: scale.Key, name: string): Promise<void> => {
  await remote.scales.retrieve(key);
  await remote.scales.dispatch(key, scale.set({ path: ["name"], value: name }));
};

describe("queries", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    await remote.connect();
  });

  describe("useRetrieve", () => {
    it("should show an edit from another client", async () => {
      const created = await createScale();
      const { result } = await renderHookSuspended(
        () => Scale.useRetrieve({ key: created.key }),
        { wrapper },
      );
      expect(result.current).toEqual(created);
      await act(async () => {
        await remote.scales.retrieve(created.key);
        await remote.scales.dispatch(
          created.key,
          scale.set({ path: ["serialNumber"], value: "88213" }),
        );
      });
      await waitFor(() => expect(result.current.serialNumber).toBe("88213"));
    });
  });

  describe("useResultList", () => {
    it("should list the matched scales and show a rename from another client", async () => {
      const [a, b] = await Promise.all([createScale(), createScale()]);
      const { result } = renderHook(
        () => Scale.useResultList({ where: { key: { in: [a.key, b.key] } } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toBe("success"));
      expect(result.current.data?.map((s) => s.key).sort()).toEqual(
        [a.key, b.key].sort(),
      );
      const renamed = `PT-104 ${id.create()}`;
      await act(async () => await renameRemotely(a.key, renamed));
      await waitFor(() =>
        expect(result.current.data?.find((s) => s.key === a.key)?.name).toBe(renamed),
      );
    });
  });

  describe("list", () => {
    it("should show a rename from another client", async () => {
      const created = await createScale();
      const { result } = renderHook(
        () =>
          Flux.useList((c) => c.scales, {
            name: "scales",
            query: { where: { key: { in: [created.key] } } },
          }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() => expect(result.current.data).toEqual([created.key]));
      const renamed = `PT-104 ${id.create()}`;
      await act(async () => await renameRemotely(created.key, renamed));
      await waitFor(() =>
        expect(result.current.getItem(created.key)?.name).toBe(renamed),
      );
    });
  });

  describe("useResult", () => {
    it("should return empty uses of an unused scale", async () => {
      const created = await createScale();
      const { result } = renderHook(
        () => Scale.useResult({ key: created.key, includeUses: true }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toBe("success"));
      expect(result.current.data?.uses).toEqual([]);
    });
  });

  describe("useCreate", () => {
    it("should create a scale", async () => {
      const { result } = renderHook(Scale.useCreate, { wrapper });
      const name = `created-${id.create()}`;
      await act(async () => {
        await result.current.updateAsync({
          ...Scale.createDraft(name, "V", { lower: 0, upper: 10 }),
        });
      });
      expect(result.current.variant).toEqual("success");
      const stored = await createTestClient().scales.retrieve(name);
      expect(stored.rawUnit).toBe("V");
      // A draft leaves each reading as it is.
      expect(stored.curve).toEqual({
        type: "map",
        raw: { lower: 0, upper: 10 },
        scaled: { lower: 0, upper: 10 },
      });
    });

    it("should number a name that another scale has", async () => {
      const { name } = await createScale();
      const { result } = renderHook(Scale.useCreate, { wrapper });
      await act(async () => {
        await result.current.updateAsync(
          Scale.createDraft(name, "V", { lower: 0, upper: 10 }),
        );
      });
      expect(result.current.variant).toEqual("success");
      expect((await createTestClient().scales.retrieve(`${name} (1)`)).rawUnit).toBe(
        "V",
      );
    });
  });

  describe("useCreateForm", () => {
    const renderCreateForm = (name: string, as = wrapper) => {
      const draft = Scale.createDraft(name, "V", { lower: 0, upper: 10 });
      const { result } = renderHook(
        () => Scale.useCreateForm({ query: null, initialValues: draft }),
        { wrapper: as },
      );
      return result;
    };

    it("should create a scale with the trimmed name", async () => {
      const name = `created-${id.create()}`;
      const result = renderCreateForm(` ${name} `);
      await act(async () => {
        expect(await result.current.saveAsync()).toBe(true);
      });
      const stored = await createTestClient().scales.retrieve(name);
      expect(stored.key).toBe(result.current.form.value().key);
      expect(stored.rawUnit).toBe("V");
    });

    it("should number a name that another scale has", async () => {
      const { name } = await createScale();
      const result = renderCreateForm(name);
      await act(async () => {
        expect(await result.current.saveAsync()).toBe(true);
      });
      expect(result.current.form.value().name).toBe(`${name} (1)`);
    });

    it("should refuse a name of only spaces", () => {
      const result = renderCreateForm("  ", createSynnaxWrapper({ client: null }));
      act(() => {
        expect(result.current.form.validate()).toBe(false);
      });
      expect(result.current.form.get(Scale.createFormPath.name).status.message).toBe(
        "Name is required",
      );
    });
  });

  describe("useRename", () => {
    it("should rename a scale", async () => {
      const created = await createScale();
      const { result } = renderHook(Scale.useRename, { wrapper });
      const renamed = `PT-104 ${id.create()}`;
      await act(async () => {
        await result.current.updateAsync({ key: created.key, name: renamed });
      });
      expect(result.current.variant).toEqual("success");
      const stored = await createTestClient().scales.retrieve(created.key);
      expect(stored.name).toBe(renamed);
    });

    it("should fail for an empty name", async () => {
      const created = await createScale();
      const { result } = renderHook(Scale.useRename, { wrapper });
      await act(async () => {
        expect(await result.current.updateAsync({ key: created.key, name: "" })).toBe(
          false,
        );
      });
      expect(result.current.variant).toEqual("error");
    });
  });

  describe("useDelete", () => {
    it("should delete a scale", async () => {
      const created = await createScale();
      const { result } = renderHook(Scale.useDelete, { wrapper });
      await act(async () => {
        await result.current.updateAsync(created.key);
      });
      expect(result.current.variant).toEqual("success");
      await expect(createTestClient().scales.retrieve(created.key)).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("useForm", () => {
    it("should send an edit of the curve and of the sensor", async () => {
      const created = await createScale();
      const { result } = await renderHookSuspended(
        () => Scale.useForm({ query: { key: created.key } }),
        { wrapper },
      );
      const due = new TimeStamp("2027-03-03T00:00:00Z");
      const curve = { type: "linear" as const, slope: 125, offset: -62.5 };
      act(() => {
        result.current.form.set(Scale.formPath.curve, curve);
        result.current.form.set(Scale.formPath.due, due);
      });
      await act(async () => expect(await result.current.flush()).toBe(true));
      const stored = await createTestClient().scales.retrieve(created.key);
      expect(stored.curve).toEqual(curve);
      expect(stored.due).toEqual(due);
    });
  });
});
