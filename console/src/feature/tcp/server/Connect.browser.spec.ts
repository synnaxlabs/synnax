// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, type task, tcp } from "@synnaxlabs/client";
import { createRunningRack, createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { TCP } from "@/feature/tcp";
import { expectNarrowPort, pasteHost } from "@/platform/address/testutil";
import { createTestSink } from "@/platform/analytics/testutil";
import { createScanTask, submitAndPassTest } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { commitFieldInput } from "@/platform/task/testutil";
import { resizePage } from "@/testutil";

const client = createTestClient();

/** Submits the form, then passes its connection test on the rack. */
const submitAndPass = async (rack: rack.Key): Promise<task.Command> =>
  await submitAndPassTest(
    client,
    await createScanTask(client, { type: TCP.Server.SCAN_TYPE, rack }),
  );

const portInput = (): HTMLInputElement =>
  screen.getByLabelText<HTMLInputElement>(/^Port/);

describe("TCP.Server.useConnectModal", () => {
  const createServer = async (): Promise<tcp.server.Server> => {
    const rack = await createRunningRack(client, TCP.Server.INTEGRATION_KEY);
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
    const rack = await createRunningRack(client, TCP.Server.INTEGRATION_KEY);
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
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: " fe80::1\n" },
    });
    commitFieldInput(portInput(), "5030");
    const { args } = await submitAndPass(rack.key);
    const address = { host: "fe80::1", port: 5030 };
    expect(args).toEqual({ device: { name, rack: rack.key, address } });
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    expect(await client.tcp.servers.retrieve({ key })).toMatchObject({
      name,
      rack: rack.key,
      address,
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
    const { args } = await submitAndPass(server.rack);
    expect(args).toMatchObject({
      device: { key: server.key, address: { host: "10.0.0.7", port: 5031 } },
    });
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
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.tcp.servers.retrieve({ key: server.key });
    expect(stored.name).toBe(renamed);
    expect(stored.address.host).toBe("10.0.0.8");
  });

  it("should show that a blank host is required at its input", async () => {
    const rack = await createRunningRack(client, TCP.Server.INTEGRATION_KEY);
    await renderModalOpener(TCP.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.change(await screen.findByPlaceholderText("Device name"), {
      target: { value: uniqueName("tcp") },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: "   " },
    });
    pressSubmit();
    expect(await screen.findByText("Host is required")).toBeTruthy();
  });

  it("should split a pasted host and port", async () => {
    await renderModalOpener(TCP.Server.useConnectModal, [{}], { client });
    const host = await screen.findByLabelText<HTMLInputElement>(/^Host/);
    expect(pasteHost("10.0.0.8:5032\n")).toBe(false);
    await waitFor(() => expect(host.value).toBe("10.0.0.8"));
    expect(portInput().value).toBe("5032");
  });

  it("should leave a pasted host with no port to the input", async () => {
    await renderModalOpener(TCP.Server.useConnectModal, [{}], { client });
    await screen.findByLabelText(/^Host/);
    expect(pasteHost("10.0.0.8")).toBe(true);
  });

  it("should put the host and the port in one row", async () => {
    await resizePage(1280, 1000);
    await renderModalOpener(TCP.Server.useConnectModal, [{}], { client });
    const host = (await screen.findByLabelText(/^Host/)).getBoundingClientRect();
    const port = portInput().getBoundingClientRect();
    expect(host.top < port.bottom && port.top < host.bottom).toBe(true);
  });

  it("should mark the host and the port as required", async () => {
    await renderModalOpener(TCP.Server.useConnectModal, [{}], { client });
    const mark = (input: HTMLElement) =>
      input.closest(".lyra-input__item")?.querySelector(".lyra-required-indicator");
    expect(mark(await screen.findByLabelText(/^Host/))).toBeTruthy();
    expect(mark(portInput())).toBeTruthy();
  });

  it("should show no port on a new server", async () => {
    await renderModalOpener(TCP.Server.useConnectModal, [{}], { client });
    await screen.findByLabelText(/^Host/);
    expect(portInput().value).toBe("");
  });

  it("should hold a typed port to the TCP port range", async () => {
    const server = await createServer();
    const { result } = await renderModalOpener(
      TCP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    commitFieldInput(
      await screen.findByDisplayValue<HTMLInputElement>("5030"),
      "70000",
    );
    await waitFor(() => expect(portInput().value).toBe("65535"));
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.tcp.servers.retrieve({ key: server.key });
    expect(stored.address.port).toBe(65535);
  });

  it("should show that a blank port is required at its input", async () => {
    const rack = await createRunningRack(client, TCP.Server.INTEGRATION_KEY);
    await renderModalOpener(TCP.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.change(await screen.findByPlaceholderText("Device name"), {
      target: { value: uniqueName("tcp") },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: "10.0.0.7" },
    });
    pressSubmit();
    expect(await screen.findByText("Port is required")).toBeTruthy();
  });

  it("should show a port error on one line under its input and move nothing", async () => {
    await resizePage(1280, 800);
    const rack = await createRunningRack(client, TCP.Server.INTEGRATION_KEY);
    await renderModalOpener(TCP.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    const host = await screen.findByLabelText(/^Host/);
    const boxes = (): number[][] =>
      [host, portInput()].map((input) => {
        const { left, width } = input.getBoundingClientRect();
        return [left, width];
      });
    const before = boxes();
    pressSubmit();
    const message = await screen.findByText("Port is required");
    expect(boxes()).toEqual(before);
    const hostError = screen.getByText("Host is required").getBoundingClientRect();
    const text = document.createRange();
    text.selectNodeContents(message);
    const { left, right, height } = text.getBoundingClientRect();
    const frame = portInput().closest(".lyra-input")?.getBoundingClientRect();
    if (frame == null) throw new Error("the port input has no frame");
    expect(message.getBoundingClientRect().height).toBe(hostError.height);
    expect(height).toBeLessThanOrEqual(hostError.height);
    expect(left).toBeGreaterThanOrEqual(frame.left);
    expect(right).toBeLessThanOrEqual(frame.right);
  });

  it("should be narrow and fit the top port", async () => {
    const server = await createServer();
    await renderModalOpener(TCP.Server.useConnectModal, [{ deviceKey: server.key }], {
      client,
    });
    const input = await screen.findByDisplayValue<HTMLInputElement>("5030");
    commitFieldInput(input, "65535");
    await waitFor(() => expect(input.value).toBe("65535"));
    expectNarrowPort(input);
  });
});
