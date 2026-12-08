// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, udp } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { UDP } from "@/feature/udp";
import { createRack, createTypedSocket } from "@/feature/udp/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("UDP socket queries", async () => {
  const rack = await createRack(client);

  it("should retrieve the socket with its status", async () => {
    const socket = await createTypedSocket(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => UDP.Socket.useRetrieve({ key: socket.key }), {
      wrapper,
    });
    await waitFor(() => expect(result.current.data?.key).toBe(socket.key));
    expect(result.current.data?.local).toEqual(socket.local);
    expect(result.current.data?.status?.owner).toEqual(
      udp.socket.resourceID(socket.key),
    );
  });

  it("should delete the socket", async () => {
    const socket = await createTypedSocket(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => UDP.Socket.useDelete(), { wrapper });
    await act(async () => {
      await result.current.updateAsync(socket.key);
    });
    await expect(client.udp.sockets.retrieve({ key: socket.key })).rejects.toThrow(
      NotFoundError,
    );
  });

  it("should rename the socket", async () => {
    const socket = await createTypedSocket(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => UDP.Socket.useRename(), { wrapper });
    const name = uniqueName("renamed");
    await act(async () => {
      await result.current.updateAsync({ key: socket.key, name });
    });
    const stored = await client.udp.sockets.retrieve({ key: socket.key });
    expect(stored.name).toBe(name);
    expect(stored.local).toEqual(socket.local);
  });
});
