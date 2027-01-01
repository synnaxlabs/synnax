// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { modbus, status, TimeSpan } from "@synnaxlabs/client";
import {
  createListPortsReply,
  createRunningRack,
  createSerialScanDriver,
  createTestClient,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Modbus } from "@/feature/modbus";
import { expectNarrowPort } from "@/platform/address/testutil";
import { Device } from "@/platform/device";
import { createScanTask, submitAndPassTest } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { answerNextCommand, commitFieldInput } from "@/platform/task/testutil";
import { getBySelector, openSection, resizePage } from "@/testutil";

const client = createTestClient();

const TEST_CONNECTION = { type: Device.TEST_CONNECTION_COMMAND_TYPE };

/** Creates a running rack with a Modbus scan task. */
const createScanRack = async () => {
  const rack = await createRunningRack(client, "modbus");
  const scan = await createScanTask(client, {
    type: Modbus.Device.SCAN_TYPE,
    rack: rack.key,
  });
  return { rack, scan };
};

describe("Modbus.Server.useConnectModal", () => {
  const createServer = async (
    connection: modbus.server.New["connection"] = {
      transport: "tcp",
      address: { host: "modbus-existing.local", port: 1502 },
      unitID: 7,
      bytesSwapped: true,
    },
    requestPolicy?: modbus.server.New["requestPolicy"],
  ) => {
    const { rack, scan } = await createScanRack();
    const server = await client.modbus.servers.create({
      rack: rack.key,
      name: uniqueName("modbus_server"),
      connection,
      requestPolicy,
    });
    return { server, scan };
  };

  it("should populate the form from an existing server", async () => {
    const { server } = await createServer();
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

  it("should say what the closed sections of a server hold", async () => {
    const { server } = await createServer(
      {
        transport: "tcp",
        address: { host: "modbus-existing.local" },
        timeout: TimeSpan.milliseconds(500),
        retries: 0,
      },
      {
        delay: TimeSpan.milliseconds(20),
        maxReadRegisters: 50,
        maxGap: 10,
        writeFunction: "single",
        maskWriteSupported: true,
      },
    );
    await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await screen.findByRole("button", {
      name: "Timing 500ms timeout, 0 retries, 20ms delay 3 changed",
    });
    screen.getByRole("button", {
      name: "Requests 50 registers, gaps up to 10, single writes, mask writes 4 changed",
    });
  });

  it("should start the cursor on the name", async () => {
    await renderModalOpener(Modbus.Server.useConnectModal, [{}], { client });
    expect(await screen.findByLabelText("Name")).toHaveFocus();
  });

  it("should create a server in the typed table", async () => {
    const { rack, scan } = await createScanRack();
    const { result } = await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    fireEvent.change(await screen.findByLabelText("Name"), {
      target: { value: uniqueName("modbus_server") },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: "gateway.local" },
    });
    commitFieldInput(screen.getByDisplayValue<HTMLInputElement>("255"), "12");
    await submitAndPassTest(client, scan);
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const server = await client.modbus.servers.retrieve({ key });
    expect(server.rack).toBe(rack.key);
    expect(server.connection).toMatchObject({
      transport: "tcp",
      address: { host: "gateway.local" },
      unitID: 12,
    });
  });

  it("should rename an existing server with no test, and write nothing else", async () => {
    const { server } = await createServer();
    const { result } = await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    const name = uniqueName("renamed");
    fireEvent.change(await screen.findByDisplayValue(server.name), {
      target: { value: name },
    });
    pressSubmit();
    expect(await result()).toBe(server.key);
    const stored = await client.modbus.servers.retrieve({ key: server.key });
    expect(stored.name).toBe(name);
    expect(stored.connection).toEqual(server.connection);
  });

  it("should keep a concurrent edit to another field", async () => {
    const { server, scan } = await createServer();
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
    await submitAndPassTest(client, scan);
    expect(await result()).toBe(server.key);
    const stored = await client.modbus.servers.retrieve({ key: server.key });
    expect(stored.name).toBe(renamed);
    expect(stored.connection).toMatchObject({ address: { host: "gateway.local" } });
  });

  it("should read a timeout typed alone as milliseconds", async () => {
    const { server, scan } = await createServer();
    const { result } = await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await screen.findByDisplayValue(server.name);
    await openSection("Timing");
    commitFieldInput(screen.getByLabelText<HTMLInputElement>("Timeout"), "500");
    await submitAndPassTest(client, scan);
    expect(await result()).toBe(server.key);
    const stored = await client.modbus.servers.retrieve({ key: server.key });
    expect(stored.connection.timeout).toBe(TimeSpan.milliseconds(500).nanoseconds);
  });

  it("should start the serial settings over on a new transport", async () => {
    const { server } = await createServer();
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
    expect(screen.queryByLabelText(/^Host/)).toBeNull();
  });

  it("should fill the serial port with one that the Driver finds", async () => {
    const rack = await createRunningRack(client, "modbus", "serial");
    const path = "/dev/ttyUSB7";
    const { answered } = await createSerialScanDriver(
      client,
      rack,
      createListPortsReply([{ path }]),
    );
    await renderModalOpener(Modbus.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.click(await screen.findByText("Serial"));
    fireEvent.click(await screen.findByRole("button", { name: "Find ports" }));
    fireEvent.mouseDown(await screen.findByText(path));
    expect(screen.getByLabelText<HTMLInputElement>(/^Serial port/).value).toBe(path);
    await answered;
  });

  it("should end with the request counters of the Driver, all in view", async () => {
    await resizePage(1280, 800);
    const { server } = await createServer();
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
    const body = getBySelector(document, ".lyra-modal__body");
    const headers = [...body.querySelectorAll(".lyra-form-section__header")];
    expect(headers.at(-1)?.textContent).toBe("Diagnostics");
    expect(screen.getByText("12.0 ms").getBoundingClientRect().bottom).toBeLessThan(
      body.getBoundingClientRect().bottom,
    );
  });

  it("should show request counters that arrive while the form is open", async () => {
    const { server } = await createServer();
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

  it("should test the connection and request policy before it saves", async () => {
    const { rack, scan } = await createScanRack();
    const { result } = await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    fireEvent.change(await screen.findByLabelText("Name"), {
      target: { value: uniqueName("modbus_server") },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: "tested.local" },
    });
    const cmd = await submitAndPassTest(client, scan);
    expect(cmd.args).toMatchObject({
      serverConnection: {
        transport: "tcp",
        address: { host: "tested.local" },
      },
      requestPolicy: { maxReadRegisters: 125, writeFunction: "multiple" },
    });
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const server = await client.modbus.servers.retrieve({ key });
    expect(server.rack).toBe(rack.key);
    expect(server.connection).toMatchObject({
      transport: "tcp",
      address: { host: "tested.local" },
    });
  });

  it("should not save a server that fails the connection test", async () => {
    const { rack, scan } = await createScanRack();
    await renderModalOpener(Modbus.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    const name = uniqueName("unreachable");
    fireEvent.change(await screen.findByLabelText("Name"), {
      target: { value: name },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: "unreachable.local" },
    });
    const { answered } = await answerNextCommand(client, scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Failed to connect to device",
    });
    pressSubmit();
    await answered;
    await screen.findByText("Failed to connect to device");
    expect(
      await client.modbus.servers.retrieve({ where: { name: { eq: name } } }),
    ).toEqual([]);
  });

  it("should ask for a name when a new server has none", async () => {
    const { rack } = await createScanRack();
    await renderModalOpener(Modbus.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    const name = await screen.findByLabelText<HTMLInputElement>("Name");
    expect(name.value).toBe("");
    pressSubmit();
    expect(await screen.findByText("Name is required")).toBeTruthy();
  });

  it("should mark the host and the serial port as required", async () => {
    await renderModalOpener(Modbus.Server.useConnectModal, [{}], { client });
    const mark = (input: HTMLElement) =>
      input.closest(".lyra-input__item")?.querySelector(".lyra-required-indicator");
    expect(mark(await screen.findByLabelText(/^Host/))).toBeTruthy();
    fireEvent.click(screen.getByText("Serial"));
    expect(mark(await screen.findByLabelText(/^Serial port/))).toBeTruthy();
  });

  it("should not show diagnostics for a new server", async () => {
    await renderModalOpener(Modbus.Server.useConnectModal, [{}], { client });
    await screen.findByText("Timing");
    expect(screen.queryByText("Diagnostics")).toBeNull();
  });

  it("should hold a typed port to the TCP port range", async () => {
    const { server, scan } = await createServer();
    const { result } = await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    const input = await screen.findByDisplayValue<HTMLInputElement>("1502");
    commitFieldInput(input, "70000");
    await waitFor(() => expect(input.value).toBe("65535"));
    await submitAndPassTest(client, scan);
    expect(await result()).toBe(server.key);
    const stored = await client.modbus.servers.retrieve({ key: server.key });
    expect(stored.connection).toMatchObject({ address: { port: 65535 } });
  });

  it("should store no port when the port is cleared", async () => {
    const { server, scan } = await createServer();
    const { result } = await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    commitFieldInput(await screen.findByDisplayValue<HTMLInputElement>("1502"), "");
    expect(screen.getByPlaceholderText("502")).toBeTruthy();
    await submitAndPassTest(client, scan);
    expect(await result()).toBe(server.key);
    const stored = await client.modbus.servers.retrieve({ key: server.key });
    expect(stored.connection).toMatchObject({
      address: { host: "modbus-existing.local" },
    });
    expect(stored.connection).not.toHaveProperty("address.port");
  });

  it("should make the port field narrow and fit the top port", async () => {
    const { server } = await createServer();
    await renderModalOpener(
      Modbus.Server.useConnectModal,
      [{ deviceKey: server.key }],
      {
        client,
      },
    );
    const input = await screen.findByDisplayValue<HTMLInputElement>("1502");
    commitFieldInput(input, "65535");
    await waitFor(() => expect(input.value).toBe("65535"));
    expectNarrowPort(input);
  });
});
