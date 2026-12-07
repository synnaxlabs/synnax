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
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { TCP } from "@/feature/tcp";
import { createTestSink } from "@/platform/analytics/testutil";
import { createRunningRack } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { commitFieldInput } from "@/platform/task/testutil";

const client = createTestClient();

describe("TCP.Server.useConnectModal", () => {
  const createServer = async (): Promise<tcp.server.Server> => {
    const rack = await createRunningRack(client, TCP.Device.INTEGRATION_KEY);
    return await client.tcp.servers.create({
      rack: rack.key,
      name: uniqueName("tcp_server"),
      address: { host: "10.0.0.7", port: 5030 },
    });
  };

  it("should populate the form from an existing server", async () => {
    const server = await createServer();
    await renderModalOpener(TCP.Server.useConnectModal, [{ deviceKey: server.key }], {
      client,
    });
    await screen.findByDisplayValue(server.name);
    expect(screen.getByDisplayValue("10.0.0.7")).toBeTruthy();
    expect(screen.getByDisplayValue("5030")).toBeTruthy();
  });

  it("should create a server with the trimmed host and report it", async () => {
    const rack = await createRunningRack(client, TCP.Device.INTEGRATION_KEY);
    const analytics = createTestSink();
    const { result } = await renderModalOpener(
      TCP.Server.useConnectModal,
      [{ rack: rack.key }],
      { client, analytics },
    );
    const name = uniqueName("tcp");
    fireEvent.change(await screen.findByPlaceholderText("Device name"), {
      target: { value: name },
    });
    fireEvent.change(screen.getByPlaceholderText("192.168.1.20"), {
      target: { value: " fe80::1\n" },
    });
    commitFieldInput(screen.getByDisplayValue<HTMLInputElement>("0"), "5030");
    pressSubmit();
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    expect(await client.tcp.servers.retrieve({ key })).toMatchObject({
      name,
      rack: rack.key,
      address: { host: "fe80::1", port: 5030 },
    });
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("device_connected", {
        integration: "tcp",
      }),
    );
  });

  it("should write only the changed fields of an existing server", async () => {
    const server = await createServer();
    const { result } = await renderModalOpener(
      TCP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    commitFieldInput(await screen.findByDisplayValue<HTMLInputElement>("5030"), "5031");
    pressSubmit();
    expect(await result()).toBe(server.key);
    const stored = await client.tcp.servers.retrieve({ key: server.key });
    expect(stored.name).toBe(server.name);
    expect(stored.address).toEqual({ host: "10.0.0.7", port: 5031 });
  });

  it("should keep a concurrent edit to another field", async () => {
    const server = await createServer();
    const { result } = await renderModalOpener(
      TCP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    fireEvent.change(await screen.findByDisplayValue("10.0.0.7"), {
      target: { value: "10.0.0.8" },
    });
    const renamed = uniqueName("renamed");
    await createTestClient().tcp.servers.dispatch(
      server.key,
      tcp.server.set({ path: ["name"], value: renamed }),
    );
    await screen.findByDisplayValue(renamed);
    pressSubmit();
    expect(await result()).toBe(server.key);
    const stored = await client.tcp.servers.retrieve({ key: server.key });
    expect(stored.name).toBe(renamed);
    expect(stored.address.host).toBe("10.0.0.8");
  });

  it("should show that a blank host is required at its input", async () => {
    const rack = await createRunningRack(client, TCP.Device.INTEGRATION_KEY);
    await renderModalOpener(TCP.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.change(await screen.findByPlaceholderText("Device name"), {
      target: { value: uniqueName("tcp") },
    });
    fireEvent.change(screen.getByPlaceholderText("192.168.1.20"), {
      target: { value: "   " },
    });
    pressSubmit();
    expect(await screen.findByText("Host is required")).toBeTruthy();
  });

  it("should put the host and the port in one row", async () => {
    await renderModalOpener(TCP.Server.useConnectModal, [{}], { client });
    const host = (
      await screen.findByPlaceholderText("192.168.1.20")
    ).getBoundingClientRect();
    const port = screen.getByDisplayValue("0").getBoundingClientRect();
    expect(host.top < port.bottom && port.top < host.bottom).toBe(true);
  });

  it("should mark the host as required and not the port, which has a value", async () => {
    await renderModalOpener(TCP.Server.useConnectModal, [{}], { client });
    const mark = (input: HTMLElement) =>
      input.closest(".lyra-input__item")?.querySelector(".lyra-required-indicator");
    expect(mark(await screen.findByPlaceholderText("192.168.1.20"))).toBeTruthy();
    expect(mark(screen.getByDisplayValue("0"))).toBeFalsy();
  });
});
