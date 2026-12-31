// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { serial } from "@synnaxlabs/client";
import {
  createListPortsReply,
  createRunningRack,
  createSerialScanDriver,
  createTestClient,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Serial } from "@/feature/serial";
import { createTestSink } from "@/platform/analytics/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { commitFieldInput, selectFromDropdown } from "@/platform/task/testutil";
import { findDialogTriggerByText } from "@/testutil";

const client = createTestClient();

const LINE: serial.port.Line = {
  baudRate: 115200,
  dataBits: 7,
  parity: "even",
  stopBits: "2",
  flowControl: "hardware",
};

describe("Serial.Port.useConnectModal", () => {
  const createPort = async (): Promise<serial.port.Port> => {
    const rack = await createRunningRack(client, Serial.Port.INTEGRATION_KEY);
    return await client.serial.ports.create({
      rack: rack.key,
      name: uniqueName("serial_port"),
      path: "/dev/ttyUSB3",
      line: LINE,
    });
  };

  it("should populate the form from an existing port", async () => {
    const port = await createPort();
    await renderModalOpener(Serial.Port.useConnectModal, [{ deviceKey: port.key }], {
      client,
    });
    await screen.findByDisplayValue(port.name);
    expect(screen.getByDisplayValue("/dev/ttyUSB3")).toBeTruthy();
    expect(screen.getByDisplayValue("115200")).toBeTruthy();
    expect(screen.getByDisplayValue("7")).toBeTruthy();
    expect(await findDialogTriggerByText("Even")).toBeTruthy();
    expect(await findDialogTriggerByText("2")).toBeTruthy();
    expect(await findDialogTriggerByText("RTS/CTS")).toBeTruthy();
  });

  it("should start with an empty, focused name", async () => {
    await renderModalOpener(Serial.Port.useConnectModal, [{}], { client });
    const name = await screen.findByPlaceholderText("Device name");
    expect(name).toHaveProperty("value", "");
    expect(document.activeElement).toBe(name);
  });

  it("should create a port with the trimmed path and line settings and report it", async () => {
    const rack = await createRunningRack(client, Serial.Port.INTEGRATION_KEY);
    const analytics = createTestSink();
    const { result } = await renderModalOpener(
      Serial.Port.useConnectModal,
      [{ rack: rack.key }],
      { client, analytics },
    );
    const name = uniqueName("serial");
    fireEvent.change(await screen.findByPlaceholderText("Device name"), {
      target: { value: name },
    });
    fireEvent.change(screen.getByLabelText(/^Port/), {
      target: { value: " /dev/ttyUSB3\n" },
    });
    commitFieldInput(screen.getByDisplayValue<HTMLInputElement>("9600"), "115200");
    commitFieldInput(screen.getByDisplayValue<HTMLInputElement>("8"), "7");
    await selectFromDropdown("None", "Even");
    await selectFromDropdown("1", "2");
    await selectFromDropdown("None", "RTS/CTS");
    pressSubmit();
    const key = await result();
    if (key == null) throw new Error("the modal closed without a port");
    expect(await client.serial.ports.retrieve({ key })).toMatchObject({
      name,
      rack: rack.key,
      path: "/dev/ttyUSB3",
      line: LINE,
    });
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("device_connected", {
        integration: "serial",
      }),
    );
  });

  it("should create a port at a path that the Driver finds", async () => {
    const rack = await createRunningRack(client, Serial.Port.INTEGRATION_KEY);
    const path = "/dev/ttyUSB7";
    const { answered } = await createSerialScanDriver(
      client,
      rack,
      createListPortsReply([{ path, description: "FT232R USB UART" }]),
    );
    const { result } = await renderModalOpener(
      Serial.Port.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    fireEvent.change(await screen.findByPlaceholderText("Device name"), {
      target: { value: uniqueName("serial") },
    });
    fireEvent.click(screen.getByRole("button", { name: "Find ports" }));
    fireEvent.mouseDown(await screen.findByText(path));
    pressSubmit();
    const key = await result();
    if (key == null) throw new Error("the modal closed without a port");
    expect(await client.serial.ports.retrieve({ key })).toMatchObject({ path });
    await answered;
  });

  it("should write only the changed fields of an existing port", async () => {
    const port = await createPort();
    const { result } = await renderModalOpener(
      Serial.Port.useConnectModal,
      [{ deviceKey: port.key }],
      { client },
    );
    commitFieldInput(
      await screen.findByDisplayValue<HTMLInputElement>("115200"),
      "9600",
    );
    pressSubmit();
    expect(await result()).toBe(port.key);
    const stored = await client.serial.ports.retrieve({ key: port.key });
    expect(stored).toMatchObject({
      name: port.name,
      path: port.path,
      line: { ...LINE, baudRate: 9600 },
    });
  });

  it("should keep a concurrent edit to another field", async () => {
    const port = await createPort();
    const { result } = await renderModalOpener(
      Serial.Port.useConnectModal,
      [{ deviceKey: port.key }],
      { client },
    );
    fireEvent.change(await screen.findByDisplayValue("/dev/ttyUSB3"), {
      target: { value: "/dev/ttyUSB4" },
    });
    const renamed = uniqueName("renamed");
    await createTestClient().serial.ports.dispatch(
      port.key,
      serial.port.set({ path: ["name"], value: renamed }),
    );
    await screen.findByDisplayValue(renamed);
    pressSubmit();
    expect(await result()).toBe(port.key);
    const stored = await client.serial.ports.retrieve({ key: port.key });
    expect(stored).toMatchObject({ name: renamed, path: "/dev/ttyUSB4" });
  });

  it("should mark the port as required", async () => {
    await renderModalOpener(Serial.Port.useConnectModal, [{}], { client });
    const port = await screen.findByLabelText(/^Port/);
    expect(
      port.closest(".lyra-input__item")?.querySelector(".lyra-required-indicator"),
    ).toBeTruthy();
  });

  it("should show the schema error of a blank port at its input", async () => {
    const rack = await createRunningRack(client, Serial.Port.INTEGRATION_KEY);
    await renderModalOpener(Serial.Port.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.change(await screen.findByPlaceholderText("Device name"), {
      target: { value: uniqueName("serial") },
    });
    fireEvent.change(screen.getByLabelText(/^Port/), {
      target: { value: "   " },
    });
    pressSubmit();
    expect(await screen.findByText("Port is required")).toBeTruthy();
  });

  it("should put the port with the baud rate and the line settings in pairs", async () => {
    await renderModalOpener(Serial.Port.useConnectModal, [{}], { client });
    const box = (el: HTMLElement) => el.getBoundingClientRect();
    const sameRow = (a: DOMRect, b: DOMRect) => a.top < b.bottom && b.top < a.bottom;
    const port = box(await screen.findByLabelText(/^Port/));
    const baudRate = box(screen.getByDisplayValue("9600"));
    const dataBits = box(screen.getByDisplayValue("8"));
    const stopBits = box(await findDialogTriggerByText("1"));
    // Parity and flow control both start at None, in that order.
    const [parity, flowControl] = screen
      .getAllByRole("button")
      .filter(
        (b) =>
          b.getAttribute("aria-haspopup") === "dialog" &&
          within(b).queryAllByText("None").length > 0,
      )
      .map(box);
    expect(sameRow(port, baudRate)).toBe(true);
    expect(sameRow(dataBits, parity)).toBe(true);
    expect(sameRow(stopBits, flowControl)).toBe(true);
    expect(dataBits.top).toBeGreaterThanOrEqual(port.bottom);
    expect(stopBits.top).toBeGreaterThanOrEqual(dataBits.bottom);
  });
});
