// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, type task, udp } from "@synnaxlabs/client";
import { createRunningRack, createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement } from "react";
import { describe, expect, it } from "vitest";

import { UDP } from "@/feature/udp";
import { expectNarrowPort, pasteHost } from "@/platform/address/testutil";
import { createTestSink } from "@/platform/analytics/testutil";
import { createScanTask, submitAndPassTest } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { commitFieldInput } from "@/platform/task/testutil";
import { CaptureStatuses, resizePage } from "@/testutil";

const client = createTestClient();

/** Submits the form, then passes its connection test on the rack. */
const submitAndPass = async (rack: rack.Key): Promise<task.Command> =>
  await submitAndPassTest(
    client,
    await createScanTask(client, { type: UDP.Socket.SCAN_TYPE, rack }),
  );

const REMOTE = "Receive only";

const portInputs = (): HTMLInputElement[] =>
  screen.getAllByLabelText<HTMLInputElement>(/^Port/);

const createSocket = async (rack: rack.Key): Promise<udp.socket.Socket> =>
  await client.udp.sockets.create({
    rack,
    name: uniqueName("udp"),
    local: { host: "127.0.0.1", port: 5032 },
    remote: { host: "10.0.0.7", port: 5031 },
  });

const expectFieldError = async (input: HTMLElement, message: string) => {
  const item = input.closest<HTMLElement>(".lyra-input__item");
  if (item == null) throw new Error("the input is in no field");
  expect(await within(item).findByText(message)).toBeTruthy();
};

const saveAndRetrieve = async (
  result: () => Promise<udp.socket.Key | null> | undefined,
  rack: rack.Key,
): Promise<udp.socket.Socket> => {
  await submitAndPass(rack);
  const key = await result();
  if (key == null) throw new Error("the modal closed without a socket");
  return await client.udp.sockets.retrieve({ key, includeStatus: true });
};

const openNew = async () => {
  const rack = await createRunningRack(client, UDP.Socket.INTEGRATION_KEY);
  let statuses: Status.NotificationSpec[] = [];
  const opened = await renderModalOpener(
    UDP.Socket.useConnectModal,
    [{ rack: rack.key }],
    {
      client,
      extra: createElement(CaptureStatuses, { onStatuses: (s) => (statuses = s) }),
    },
  );
  fireEvent.change(await screen.findByPlaceholderText("Device name"), {
    target: { value: uniqueName("udp") },
  });
  return { ...opened, rack, statuses: () => statuses };
};

describe("UDP.Socket.useConnectModal", () => {
  it("should populate the form from an existing socket", async () => {
    const rack = await createRunningRack(client, UDP.Socket.INTEGRATION_KEY);
    const socket = await createSocket(rack.key);
    await renderModalOpener(UDP.Socket.useConnectModal, [{ deviceKey: socket.key }], {
      client,
    });
    await screen.findByDisplayValue(socket.name);
    expect(screen.getByDisplayValue("127.0.0.1")).toBeTruthy();
    expect(screen.getByDisplayValue("5032")).toBeTruthy();
    expect(screen.getByDisplayValue("10.0.0.7")).toBeTruthy();
    expect(screen.getByDisplayValue("5031")).toBeTruthy();
  });

  it("should save a socket with no remote at its trimmed local address", async () => {
    const { result, rack } = await openNew();
    fireEvent.change(screen.getByPlaceholderText("All interfaces"), {
      target: { value: " 127.0.0.1\n" },
    });
    commitFieldInput(portInputs()[0], "5032");
    const socket = await saveAndRetrieve(result, rack.key);
    expect(socket.rack).toBe(rack.key);
    expect(socket.local).toEqual({ host: "127.0.0.1", port: 5032 });
    expect(socket.remote).toBeUndefined();
  });

  it("should keep a space at an end while a person types and save without it", async () => {
    const { result, rack } = await openNew();
    const name = uniqueName("udp");
    const input = screen.getByPlaceholderText<HTMLInputElement>("Device name");
    fireEvent.change(input, { target: { value: ` ${name} ` } });
    expect(input.value).toBe(` ${name} `);
    commitFieldInput(portInputs()[0], "5032");
    const socket = await saveAndRetrieve(result, rack.key);
    expect(socket.name).toBe(name);
  });

  it("should test the addresses as the socket stores them", async () => {
    const { rack } = await openNew();
    const name = screen.getByPlaceholderText<HTMLInputElement>("Device name").value;
    commitFieldInput(portInputs()[0], "5032");
    fireEvent.change(screen.getByPlaceholderText(REMOTE), {
      target: { value: "10.0.0.7" },
    });
    commitFieldInput(portInputs()[1], "5031");
    const { args } = await submitAndPass(rack.key);
    expect(args).toEqual({
      device: {
        name,
        rack: rack.key,
        local: { port: 5032 },
        remote: { host: "10.0.0.7", port: 5031 },
      },
    });
  });

  it("should store a status that says nothing monitors the connection", async () => {
    const { result, rack } = await openNew();
    commitFieldInput(portInputs()[0], "5032");
    const socket = await saveAndRetrieve(result, rack.key);
    expect(socket.status).toMatchObject({
      variant: "disabled",
      message: "Connection not monitored",
      details: { rack: rack.key, socket: socket.key },
    });
  });

  it("should save the trimmed address that it sends to", async () => {
    const { result, rack } = await openNew();
    fireEvent.change(screen.getByPlaceholderText(REMOTE), {
      target: { value: " 10.0.0.7\n" },
    });
    commitFieldInput(portInputs()[1], "5031");
    const socket = await saveAndRetrieve(result, rack.key);
    expect(socket.local).toEqual({});
    expect(socket.remote).toEqual({ host: "10.0.0.7", port: 5031 });
  });

  it("should only receive once the address that it sends to is empty", async () => {
    const rack = await createRunningRack(client, UDP.Socket.INTEGRATION_KEY);
    const created = await createSocket(rack.key);
    const { result } = await renderModalOpener(
      UDP.Socket.useConnectModal,
      [{ deviceKey: created.key }],
      { client },
    );
    await screen.findByDisplayValue(created.name);
    fireEvent.change(screen.getByPlaceholderText(REMOTE), { target: { value: "" } });
    expect(portInputs()[1].value).toBe("");
    const saved = await saveAndRetrieve(result, rack.key);
    expect(saved.local).toEqual({ host: "127.0.0.1", port: 5032 });
    expect(saved.remote).toBeUndefined();
  });

  it("should keep the port when a person types the address again", async () => {
    const rack = await createRunningRack(client, UDP.Socket.INTEGRATION_KEY);
    const created = await createSocket(rack.key);
    const { result } = await renderModalOpener(
      UDP.Socket.useConnectModal,
      [{ deviceKey: created.key }],
      { client },
    );
    await screen.findByDisplayValue(created.name);
    const host = screen.getByPlaceholderText(REMOTE);
    fireEvent.change(host, { target: { value: "" } });
    fireEvent.change(host, { target: { value: "10.0.0.8" } });
    const saved = await saveAndRetrieve(result, rack.key);
    expect(saved.remote).toEqual({ host: "10.0.0.8", port: 5031 });
  });

  it("should split a pasted address and port in each address field", async () => {
    const { result, rack } = await openNew();
    expect(pasteHost("127.0.0.1:5032", /^Listen on/)).toBe(false);
    expect(pasteHost("10.0.0.8:5033", /^Send to/)).toBe(false);
    expect(await saveAndRetrieve(result, rack.key)).toMatchObject({
      local: { host: "127.0.0.1", port: 5032 },
      remote: { host: "10.0.0.8", port: 5033 },
    });
  });

  it("should put each address with its port in one row", async () => {
    await resizePage(1280, 1000);
    const rack = await createRunningRack(client, UDP.Socket.INTEGRATION_KEY);
    const socket = await createSocket(rack.key);
    await renderModalOpener(UDP.Socket.useConnectModal, [{ deviceKey: socket.key }], {
      client,
    });
    await screen.findByDisplayValue(socket.name);
    const box = (value: string) =>
      screen.getByDisplayValue(value).getBoundingClientRect();
    const sameRow = (a: DOMRect, b: DOMRect) => a.top < b.bottom && b.top < a.bottom;
    expect(sameRow(box("127.0.0.1"), box("5032"))).toBe(true);
    expect(sameRow(box("10.0.0.7"), box("5031"))).toBe(true);
    expect(box("10.0.0.7").top).toBeGreaterThanOrEqual(box("5032").bottom);
  });

  it("should show a listen address that is not an IP address on its field", async () => {
    await openNew();
    fireEvent.change(screen.getByPlaceholderText("All interfaces"), {
      target: { value: "localhost" },
    });
    commitFieldInput(portInputs()[0], "5032");
    pressSubmit();
    await expectFieldError(
      screen.getByPlaceholderText("All interfaces"),
      "Listen address must be an IP address",
    );
  });

  it("should ask for a port on its field when the device only receives", async () => {
    await openNew();
    pressSubmit();
    await expectFieldError(screen.getByPlaceholderText("Any"), "Port is required");
  });

  it("should show a remote host that is not a host only on its field", async () => {
    const { statuses } = await openNew();
    const host = screen.getByPlaceholderText(REMOTE);
    fireEvent.change(host, { target: { value: "plc:502" } });
    commitFieldInput(portInputs()[1], "5031");
    pressSubmit();
    await expectFieldError(
      host,
      "Host must be a hostname or an IP address, with no scheme, port, path, or brackets",
    );
    expect(statuses()).toEqual([]);
  });

  it("should ask for the port that it sends to only on its field", async () => {
    const { statuses } = await openNew();
    fireEvent.change(screen.getByPlaceholderText(REMOTE), {
      target: { value: "10.0.0.7" },
    });
    pressSubmit();
    await expectFieldError(portInputs()[1], "Port is required");
    expect(statuses()).toEqual([]);
  });

  it("should show a blank remote host on its field", async () => {
    await openNew();
    const host = screen.getByPlaceholderText(REMOTE);
    fireEvent.change(host, { target: { value: "  " } });
    commitFieldInput(portInputs()[1], "5031");
    pressSubmit();
    await expectFieldError(host, "Host is required");
  });

  it("should keep a concurrent edit to another field", async () => {
    const rack = await createRunningRack(client, UDP.Socket.INTEGRATION_KEY);
    const socket = await createSocket(rack.key);
    const { result } = await renderModalOpener(
      UDP.Socket.useConnectModal,
      [{ deviceKey: socket.key }],
      { client },
    );
    fireEvent.change(await screen.findByDisplayValue("10.0.0.7"), {
      target: { value: "10.0.0.8" },
    });
    const renamed = uniqueName("renamed");
    await createTestClient().udp.sockets.dispatch(
      socket.key,
      udp.socket.set({ path: ["name"], value: renamed }),
    );
    await screen.findByDisplayValue(renamed);
    await submitAndPass(rack.key);
    expect(await result()).toBe(socket.key);
    const stored = await client.udp.sockets.retrieve({ key: socket.key });
    expect(stored.name).toBe(renamed);
    expect(stored.remote?.host).toBe("10.0.0.8");
  });

  it("should send device_connected when it creates a socket", async () => {
    const rack = await createRunningRack(client, UDP.Socket.INTEGRATION_KEY);
    const analytics = createTestSink();
    const { result } = await renderModalOpener(
      UDP.Socket.useConnectModal,
      [{ rack: rack.key }],
      { client, analytics },
    );
    fireEvent.change(await screen.findByPlaceholderText("Device name"), {
      target: { value: uniqueName("udp") },
    });
    commitFieldInput(portInputs()[0], "5032");
    await saveAndRetrieve(result, rack.key);
    expect(analytics.capture).toHaveBeenCalledWith("device_connected", {
      integration: "udp",
    });
  });

  it("should not send device_connected when it edits a socket", async () => {
    const rack = await createRunningRack(client, UDP.Socket.INTEGRATION_KEY);
    const socket = await createSocket(rack.key);
    const analytics = createTestSink();
    const { result } = await renderModalOpener(
      UDP.Socket.useConnectModal,
      [{ deviceKey: socket.key }],
      { client, analytics },
    );
    await screen.findByDisplayValue(socket.name);
    await saveAndRetrieve(result, rack.key);
    expect(analytics.capture).not.toHaveBeenCalledWith(
      "device_connected",
      expect.anything(),
    );
  });

  it("should hold typed ports to the UDP port range", async () => {
    const rack = await createRunningRack(client, UDP.Socket.INTEGRATION_KEY);
    const created = await createSocket(rack.key);
    const { result } = await renderModalOpener(
      UDP.Socket.useConnectModal,
      [{ deviceKey: created.key }],
      { client },
    );
    await screen.findByDisplayValue(created.name);
    const [local, remote] = portInputs();
    commitFieldInput(local, "70000");
    commitFieldInput(remote, "80000");
    const saved = await saveAndRetrieve(result, rack.key);
    expect(saved.local.port).toBe(65535);
    expect(saved.remote?.port).toBe(65535);
  });

  it.each(["", "0"])(
    "should let the operating system pick a local port of %j",
    async (typed) => {
      const rack = await createRunningRack(client, UDP.Socket.INTEGRATION_KEY);
      const created = await createSocket(rack.key);
      const { result } = await renderModalOpener(
        UDP.Socket.useConnectModal,
        [{ deviceKey: created.key }],
        { client },
      );
      commitFieldInput(
        await screen.findByDisplayValue<HTMLInputElement>("5032"),
        typed,
      );
      expect(screen.getByPlaceholderText("Any")).toBe(portInputs()[0]);
      const saved = await saveAndRetrieve(result, rack.key);
      expect(saved.local).toEqual({ host: "127.0.0.1" });
    },
  );

  it("should make each port field narrow and fit the top port", async () => {
    const rack = await createRunningRack(client, UDP.Socket.INTEGRATION_KEY);
    const created = await createSocket(rack.key);
    await renderModalOpener(UDP.Socket.useConnectModal, [{ deviceKey: created.key }], {
      client,
    });
    await screen.findByDisplayValue(created.name);
    for (const input of portInputs()) {
      commitFieldInput(input, "65535");
      await waitFor(() => expect(input.value).toBe("65535"));
      expectNarrowPort(input);
    }
  });
});
