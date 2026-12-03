// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { modbus, status, TimeSpan } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Modbus } from "@/feature/modbus";
import { createRunningRack } from "@/platform/device/testutil";
import { pressSaveTrigger, renderModalOpener } from "@/platform/modals/testutil";
import { commitFieldInput } from "@/platform/task/testutil";

const client = createTestClient();

describe("Modbus.Server.useConnectModal", () => {
  const createServer = async (
    connection: modbus.server.New["connection"] = {
      transport: "tcp",
      address: { host: "modbus-existing.local", port: 1502 },
      unitId: 7,
      bytesSwapped: true,
    },
  ): Promise<modbus.server.Server> => {
    const rack = await createRunningRack(client, "modbus");
    return await client.modbus.servers.create({
      rack: rack.key,
      name: uniqueName("modbus_server"),
      connection,
    });
  };

  it("should populate the form from an existing server", async () => {
    const server = await createServer();
    await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await screen.findByDisplayValue(server.name);
    expect(screen.getByDisplayValue("modbus-existing.local")).toBeTruthy();
    expect(screen.getByDisplayValue("1502")).toBeTruthy();
    expect(screen.getByDisplayValue("7")).toBeTruthy();
    expect(screen.getByText("Little-endian")).toBeTruthy();
  });

  it("should create a server in the typed table", async () => {
    const rack = await createRunningRack(client, "modbus");
    const { result } = await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    fireEvent.change(await screen.findByPlaceholderText("localhost"), {
      target: { value: "gateway.local" },
    });
    commitFieldInput(screen.getByDisplayValue<HTMLInputElement>("255"), "12");
    pressSaveTrigger();
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const server = await client.modbus.servers.retrieve({ key });
    expect(server.rack).toBe(rack.key);
    expect(server.connection).toMatchObject({
      transport: "tcp",
      address: { host: "gateway.local", port: 502 },
      unitId: 12,
    });
  });

  it("should write only the changed fields of an existing server", async () => {
    const server = await createServer();
    const { result } = await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    const name = uniqueName("renamed");
    fireEvent.change(await screen.findByDisplayValue(server.name), {
      target: { value: name },
    });
    pressSaveTrigger();
    expect(await result()).toBe(server.key);
    const stored = await client.modbus.servers.retrieve({ key: server.key });
    expect(stored.name).toBe(name);
    expect(stored.connection).toEqual(server.connection);
  });

  it("should keep a concurrent edit to another field", async () => {
    const server = await createServer();
    const { result } = await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    fireEvent.change(await screen.findByDisplayValue("modbus-existing.local"), {
      target: { value: "gateway.local" },
    });
    const renamed = uniqueName("renamed");
    await createTestClient().modbus.servers.dispatch(
      server.key,
      modbus.server.set({ path: ["name"], value: renamed }),
    );
    await screen.findByDisplayValue(renamed);
    pressSaveTrigger();
    expect(await result()).toBe(server.key);
    const stored = await client.modbus.servers.retrieve({ key: server.key });
    expect(stored.name).toBe(renamed);
    expect(stored.connection).toMatchObject({ address: { host: "gateway.local" } });
  });

  it("should read a timeout typed alone as milliseconds", async () => {
    const server = await createServer();
    const { result } = await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await screen.findByDisplayValue(server.name);
    commitFieldInput(screen.getByLabelText<HTMLInputElement>("Timeout"), "500");
    pressSaveTrigger();
    expect(await result()).toBe(server.key);
    const stored = await client.modbus.servers.retrieve({ key: server.key });
    expect(stored.connection.timeout).toBe(TimeSpan.milliseconds(500).nanoseconds);
  });

  it("should start the serial settings over on a new transport", async () => {
    const server = await createServer();
    await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await screen.findByDisplayValue(server.name);
    fireEvent.click(screen.getByText("Serial"));
    await waitFor(() =>
      expect(screen.getByLabelText<HTMLInputElement>("Unit ID").value).toBe("1"),
    );
    expect(screen.getByText("Little-endian")).toBeTruthy();
    expect(screen.queryByPlaceholderText("localhost")).toBeNull();
  });

  it("should show the request counters that the Driver reports", async () => {
    const server = await createServer();
    await client.statuses.set(
      status.create<typeof modbus.server.statusDetailsZ>({
        owner: modbus.server.resourceID(server.key),
        variant: "success",
        message: "Connected",
        details: {
          rack: server.rack,
          server: server.key,
          connected: true,
          stats: {
            requests: 41,
            retries: 3,
            timeouts: 2,
            exceptions: 5,
            lastResponse: TimeSpan.microseconds(4500),
            maxResponse: TimeSpan.milliseconds(12),
          },
        },
      }),
    );
    await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    expect(await screen.findByText("41")).toBeTruthy();
    expect(screen.getByText("4.5 ms")).toBeTruthy();
    expect(screen.getByText("12.0 ms")).toBeTruthy();
  });

  it("should show request counters that arrive while the form is open", async () => {
    const server = await createServer();
    await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    expect(await screen.findByText("No requests counted yet")).toBeTruthy();
    await client.statuses.set(
      status.create<typeof modbus.server.statusDetailsZ>({
        owner: modbus.server.resourceID(server.key),
        variant: "success",
        message: "Connected",
        details: {
          rack: server.rack,
          server: server.key,
          connected: true,
          stats: {
            requests: 17,
            retries: 0,
            timeouts: 0,
            exceptions: 0,
            lastResponse: TimeSpan.milliseconds(2),
            maxResponse: TimeSpan.milliseconds(3),
          },
        },
      }),
    );
    expect(await screen.findByText("17")).toBeTruthy();
  });

  it("should not show diagnostics for a new server", async () => {
    await renderModalOpener(Modbus.Server.useConnectModal, [{}], { client });
    await screen.findByText("Timing");
    expect(screen.queryByText("Diagnostics")).toBeNull();
  });
});
