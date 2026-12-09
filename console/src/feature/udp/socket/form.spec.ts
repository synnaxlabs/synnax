// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { udp } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { renderHookSuspended } from "@synnaxlabs/pluto/testutil";
import { TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { UDP } from "@/feature/udp";
import { createRack, createTypedSocket } from "@/feature/udp/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("UDP.Socket.formSchema", () => {
  it("should require a Driver", () => {
    const result = UDP.Socket.formSchema.safeParse({
      ...UDP.Socket.INITIAL_VALUES,
      name: "socket",
      localPort: 5000,
    });
    expect(result.error?.issues).toEqual([
      expect.objectContaining({ path: ["rack"], message: "Driver is required" }),
    ]);
  });
});

describe("UDP.Socket.useForm", () => {
  it("should show changes that another client makes to the socket", async () => {
    const rack = await createRack(client);
    const { key } = await createTypedSocket(client, rack.key);
    const socket = await client.udp.sockets.retrieve({ key, includeStatus: true });
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = await renderHookSuspended(
      () =>
        UDP.Socket.useForm({
          query: { key: socket.key },
          initialValues: UDP.Socket.INITIAL_VALUES,
        }),
      { wrapper },
    );
    const { formPath } = UDP.Socket;
    const name = () =>
      result.current.form.get(formPath.name, { optional: true })?.value;
    const statusMessage = () =>
      result.current.form.get(formPath.status, { optional: true })?.value?.message;
    await waitFor(() => expect(name()).toBe(socket.name));
    const other = createTestClient();
    const message = uniqueName("message");
    await other.statuses.set({
      key: socket.status?.key,
      owner: udp.socket.resourceID(socket.key),
      name: socket.name,
      variant: "warning",
      message,
      time: TimeStamp.now(),
      details: { rack: rack.key, socket: socket.key },
    });
    await waitFor(() => expect(statusMessage()).toBe(message));
    const renamed = uniqueName("renamed");
    await other.udp.sockets.dispatch(
      socket.key,
      udp.socket.set({ path: ["name"], value: renamed }),
    );
    await waitFor(() => expect(name()).toBe(renamed));
    expect(statusMessage()).toBe(message);
  });
});
