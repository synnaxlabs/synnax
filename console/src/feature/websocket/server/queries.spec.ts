// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { websocket } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { WebSocket } from "@/feature/websocket";
import { createServer } from "@/feature/websocket/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("WebSocket server queries", async () => {
  const rack = await client.racks.create({ name: uniqueName("websocket_rack") });

  describe("useRetrieve", () => {
    it("should retrieve the server with its status", async () => {
      const server = await createServer(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(
        () => WebSocket.Server.useRetrieve({ key: server.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => expect(result.current.data?.name).toBe(server.name));
      expect(result.current.data?.status?.owner).toEqual(
        websocket.server.resourceID(server.key),
      );
    });
  });

  describe("useRename", () => {
    it("should rename the server", async () => {
      const server = await createServer(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => WebSocket.Server.useRename(), { wrapper });
      const name = uniqueName("renamed");
      await act(async () => {
        await result.current.updateAsync({ key: server.key, name });
      });
      expect((await client.websocket.servers.retrieve({ key: server.key })).name).toBe(
        name,
      );
    });
  });

  describe("useDelete", () => {
    it("should delete the server", async () => {
      const server = await createServer(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => WebSocket.Server.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync(server.key);
      });
      await expect(
        client.websocket.servers.retrieve({ where: { key: { eq: server.key } } }),
      ).resolves.toEqual([]);
    });
  });

  describe("useForm", () => {
    it("should keep one key across a retried create", async () => {
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const name = uniqueName("websocket_server");
      const missingRack = 4_000_000;
      const { result } = renderHook(
        () =>
          WebSocket.Server.useForm({
            query: null,
            initialValues: {
              ...WebSocket.Server.INITIAL_VALUES,
              name,
              rack: missingRack,
              address: { host: "10.0.0.7", port: 8765 },
            },
          }),
        { wrapper },
      );
      const { formPath } = WebSocket.Server;
      expect(await act(async () => await result.current.saveAsync())).toBe(false);
      const key = result.current.form.get(formPath.key).value;
      expect(key).not.toBe("");
      act(() => result.current.form.set(formPath.rack, rack.key));
      expect(await act(async () => await result.current.saveAsync())).toBe(true);
      expect(result.current.form.get(formPath.key).value).toBe(key);
      const servers = await client.websocket.servers.retrieve({
        where: { name: { eq: name } },
      });
      expect(servers.map((s) => s.key)).toEqual([key]);
    });

    it("should update a server whose create committed before a lost reply", async () => {
      const server = await createServer(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const name = uniqueName("renamed");
      const { result } = renderHook(
        () =>
          WebSocket.Server.useForm({
            query: null,
            initialValues: { ...WebSocket.Server.formSchema.parse(server), name },
          }),
        { wrapper },
      );
      expect(await act(async () => await result.current.saveAsync())).toBe(true);
      const stored = await client.websocket.servers.retrieve({ key: server.key });
      expect(stored.name).toBe(name);
      expect(stored.address).toEqual(server.address);
    });
  });
});
