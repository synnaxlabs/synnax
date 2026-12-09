// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { modbus } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Modbus } from "@/feature/modbus";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("Modbus server queries", async () => {
  const rack = await client.racks.create({ name: uniqueName("modbus_rack") });
  const createServer = async (): Promise<modbus.server.Server> =>
    await client.modbus.servers.create({
      rack: rack.key,
      name: uniqueName("modbus_server"),
      connection: { transport: "tcp", address: { host: "localhost", port: 502 } },
    });

  describe("useRetrieve", () => {
    it("should retrieve the server with its status", async () => {
      const server = await createServer();
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(
        () => Modbus.Server.useRetrieve({ key: server.key }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.data?.name).toBe(server.name));
      expect(result.current.data?.status?.owner).toEqual(
        modbus.server.resourceID(server.key),
      );
    });
  });

  describe("useRename", () => {
    it("should rename the server", async () => {
      const server = await createServer();
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => Modbus.Server.useRename(), { wrapper });
      const name = uniqueName("renamed");
      await act(async () => {
        await result.current.updateAsync({ key: server.key, name });
      });
      expect((await client.modbus.servers.retrieve({ key: server.key })).name).toBe(
        name,
      );
    });
  });

  describe("useDelete", () => {
    it("should delete the server", async () => {
      const server = await createServer();
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => Modbus.Server.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync(server.key);
      });
      await expect(
        client.modbus.servers.retrieve({ where: { key: { eq: server.key } } }),
      ).resolves.toEqual([]);
    });
  });

  describe("useForm", () => {
    it("should keep one key across a retried create", async () => {
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const name = uniqueName("modbus_server");
      const missingRack = 4_000_000;
      const { result } = renderHook(
        () =>
          Modbus.Server.useForm({
            query: null,
            initialValues: { ...Modbus.Server.INITIAL_VALUES, name, rack: missingRack },
          }),
        { wrapper },
      );
      const { formPath } = Modbus.Server;
      act(() =>
        result.current.form.set(
          deep.variant(formPath.connection, "transport", "tcp").address.host,
          "plc.local",
        ),
      );
      expect(await act(async () => await result.current.saveAsync())).toBe(false);
      const key = result.current.form.get(formPath.key).value;
      expect(key).not.toBe("");
      act(() => result.current.form.set(formPath.rack, rack.key));
      expect(await act(async () => await result.current.saveAsync())).toBe(true);
      expect(result.current.form.get(formPath.key).value).toBe(key);
      const servers = await client.modbus.servers.retrieve({
        where: { name: { eq: name } },
      });
      expect(servers.map((s) => s.key)).toEqual([key]);
    });

    it("should update a server whose create committed before a lost reply", async () => {
      const server = await createServer();
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const name = uniqueName("renamed");
      const { result } = renderHook(
        () =>
          Modbus.Server.useForm({
            query: null,
            initialValues: { ...Modbus.Server.formSchema.parse(server), name },
          }),
        { wrapper },
      );
      expect(await act(async () => await result.current.saveAsync())).toBe(true);
      const stored = await client.modbus.servers.retrieve({ key: server.key });
      expect(stored.name).toBe(name);
    });
  });
});
