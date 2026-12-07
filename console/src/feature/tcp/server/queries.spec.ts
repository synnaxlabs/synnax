// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { tcp } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { TCP } from "@/feature/tcp";
import { createServer } from "@/feature/tcp/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("TCP server queries", async () => {
  const rack = await client.racks.create({ name: uniqueName("tcp_rack") });

  describe("useRetrieve", () => {
    it("should retrieve the server with its status", async () => {
      const server = await createServer(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => TCP.Server.useRetrieve({ key: server.key }), {
        wrapper,
      });
      await waitFor(() => expect(result.current.data?.name).toBe(server.name));
      expect(result.current.data?.status?.owner).toEqual(
        tcp.server.resourceID(server.key),
      );
    });
  });

  describe("useDelete", () => {
    it("should delete the server", async () => {
      const server = await createServer(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => TCP.Server.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync(server.key);
      });
      await expect(
        client.tcp.servers.retrieve({ where: { key: { eq: server.key } } }),
      ).resolves.toEqual([]);
    });
  });
});
