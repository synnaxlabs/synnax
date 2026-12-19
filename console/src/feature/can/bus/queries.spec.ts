// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { can } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type PropsWithChildren, Suspense } from "react";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { createBus, createBusRack } from "@/feature/can/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("CAN bus queries", async () => {
  const rack = await createBusRack(client);

  describe("useRetrieve", () => {
    it("should retrieve the bus with its status", async () => {
      const bus = await createBus(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => CAN.Bus.useRetrieve({ key: bus.key }), {
        wrapper,
      });
      await waitFor(() => expect(result.current.data?.name).toBe(bus.name));
      expect(result.current.data?.status).toMatchObject({
        variant: "info",
        message: "Waiting for the Driver",
        details: { bus: bus.key, connected: false },
      });
    });
  });

  describe("useMultiple", () => {
    it("should retrieve the buses of a rack", async () => {
      const own = await createBusRack(client);
      const buses = [
        await createBus(client, own.key),
        await createBus(client, own.key),
      ];
      const Synnax = await createAsyncSynnaxWrapper({ client });
      const wrapper = ({ children }: PropsWithChildren) =>
        createElement(
          Synnax,
          null,
          createElement(Suspense, { fallback: null }, children),
        );
      // useMultiple suspends, and a render that suspends at once commits only inside an
      // awaited act.
      let result!: { current: can.bus.Bus[] | null };
      await act(async () => {
        ({ result } = renderHook(
          () => CAN.Bus.useMultiple({ where: { rack: { eq: own.key } } }),
          { wrapper },
        ));
      });
      await waitFor(() =>
        expect(result.current?.map(({ key }) => key).sort()).toEqual(
          buses.map(({ key }) => key).sort(),
        ),
      );
    });
  });

  describe("useDelete", () => {
    it("should delete the bus", async () => {
      const bus = await createBus(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => CAN.Bus.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync(bus.key);
      });
      await expect(
        client.can.buses.retrieve({ where: { key: { eq: bus.key } } }),
      ).resolves.toEqual([]);
    });
  });

  describe("useRename", () => {
    it("should rename the bus and keep its adapter", async () => {
      const bus = await createBus(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => CAN.Bus.useRename(), { wrapper });
      const name = uniqueName("renamed");
      await act(async () => {
        await result.current.updateAsync({ key: bus.key, name });
      });
      const stored = await client.can.buses.retrieve({ key: bus.key });
      expect(stored.name).toBe(name);
      expect(stored.adapter).toEqual(bus.adapter);
    });
  });

  describe("useForm", () => {
    it("should keep one key across a retried create", async () => {
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const name = uniqueName("can_bus");
      const missingRack = 4_000_000;
      const { result } = renderHook(
        () =>
          CAN.Bus.useForm({
            query: null,
            initialValues: {
              ...CAN.Bus.INITIAL_VALUES,
              name,
              adapter: { backend: "socketcan", interface: "can0" },
              rack: missingRack,
            },
          }),
        { wrapper },
      );
      const { formPath } = CAN.Bus;
      expect(await act(async () => await result.current.saveAsync())).toBe(false);
      const key = result.current.form.get(formPath.key).value;
      expect(key).not.toBe("");
      act(() => result.current.form.set(formPath.rack, rack.key));
      expect(await act(async () => await result.current.saveAsync())).toBe(true);
      expect(result.current.form.get(formPath.key).value).toBe(key);
      const buses = await client.can.buses.retrieve({
        where: { name: { eq: name } },
      });
      expect(buses.map((p) => p.key)).toEqual([key]);
    });

    it("should update a bus whose create committed before a lost reply", async () => {
      const bus = await createBus(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const name = uniqueName("renamed");
      const { result } = renderHook(
        () =>
          CAN.Bus.useForm({
            query: null,
            initialValues: { ...CAN.Bus.formSchema.parse(bus), name },
          }),
        { wrapper },
      );
      expect(await act(async () => await result.current.saveAsync())).toBe(true);
      const stored = await client.can.buses.retrieve({ key: bus.key });
      expect(stored.name).toBe(name);
    });
  });
});
