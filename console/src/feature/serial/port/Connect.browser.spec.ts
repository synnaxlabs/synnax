// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, serial, type task } from "@synnaxlabs/client";
import {
  createListPortsReply,
  createRunningRack,
  createTestClient,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Serial } from "@/feature/serial";
import { createTestSink } from "@/platform/analytics/testutil";
import { Device } from "@/platform/device";
import { createScanTask, submitAndPassTest } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import {
  answerCommandsUntil,
  commitFieldInput,
  selectFromDropdown,
} from "@/platform/task/testutil";
import { findDialogTriggerByText, resizePage } from "@/testutil";

const client = createTestClient();

const TEST_CONNECTION = Device.TEST_CONNECTION_COMMAND_TYPE;

/** Submits the form, then passes its connection test on the rack. */
const submitAndPass = async (rack: rack.Key): Promise<task.Command> =>
  await submitAndPassTest(
    client,
    await createScanTask(client, { type: serial.SCAN_TYPE, rack }),
  );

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
    const flowControl = screen.getByRole("button", { name: "RTS/CTS" });
    expect(flowControl.classList.contains("lyra--selected")).toBe(true);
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
    fireEvent.change(screen.getByLabelText(/^Serial port/), {
      target: { value: " /dev/ttyUSB3\n" },
    });
    commitFieldInput(screen.getByDisplayValue<HTMLInputElement>("9600"), "115200");
    commitFieldInput(screen.getByDisplayValue<HTMLInputElement>("8"), "7");
    await selectFromDropdown("None", "Even");
    await selectFromDropdown("1", "2");
    fireEvent.click(screen.getByRole("button", { name: "RTS/CTS" }));
    const { args } = await submitAndPass(rack.key);
    expect(args).toEqual({
      device: { name, rack: rack.key, path: "/dev/ttyUSB3", line: LINE },
    });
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
    const scan = await createScanTask(client, {
      type: serial.SCAN_TYPE,
      rack: rack.key,
    });
    const { answered } = await answerCommandsUntil(client, [scan], TEST_CONNECTION, {
      list_ports: createListPortsReply([{ path, description: "FT232R USB UART" }]),
    });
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
    expect((await answered).map(({ type }) => type)).toEqual([
      "list_ports",
      TEST_CONNECTION,
    ]);
    const key = await result();
    if (key == null) throw new Error("the modal closed without a port");
    expect(await client.serial.ports.retrieve({ key })).toMatchObject({ path });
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
    await submitAndPass(port.rack);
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
    await submitAndPass(port.rack);
    expect(await result()).toBe(port.key);
    const stored = await client.serial.ports.retrieve({ key: port.key });
    expect(stored).toMatchObject({ name: renamed, path: "/dev/ttyUSB4" });
  });

  it("should mark the port as required", async () => {
    await renderModalOpener(Serial.Port.useConnectModal, [{}], { client });
    const port = await screen.findByLabelText(/^Serial port/);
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
    fireEvent.change(screen.getByLabelText(/^Serial port/), {
      target: { value: "   " },
    });
    pressSubmit();
    expect(await screen.findByText("Port is required")).toBeTruthy();
  });

  it("should put the baud rate with the data bits, and the parity with the stop bits", async () => {
    await resizePage(1280, 1000);
    await renderModalOpener(Serial.Port.useConnectModal, [{}], { client });
    await screen.findByLabelText(/^Serial port/);
    const label = (text: string) => screen.getByText(text).getBoundingClientRect();
    const [baudRate, dataBits, parity, stopBits, flowControl] = [
      "Baud rate",
      "Data bits",
      "Parity",
      "Stop bits",
      "Flow control",
    ].map(label);
    expect(dataBits.top).toBeCloseTo(baudRate.top, 0);
    expect(stopBits.top).toBeCloseTo(parity.top, 0);
    expect(stopBits.left).toBeCloseTo(dataBits.left, 0);
    expect(parity.top).toBeGreaterThan(baudRate.bottom);
    expect(flowControl.top).toBeGreaterThan(parity.bottom);
  });
});
