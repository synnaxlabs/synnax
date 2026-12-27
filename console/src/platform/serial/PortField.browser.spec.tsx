// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack, type serial } from "@synnaxlabs/client";
import {
  createListPortsReply,
  createSerialScanDriver,
  createTestClient,
  type DriverReply,
} from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { createRunningRack } from "@/platform/device/testutil";
import { Serial } from "@/platform/serial";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

const schema = z.object({ rack: rack.keyZ, path: z.string() });

const path = deep.path<z.infer<typeof schema>>();

interface FixtureProps {
  rack: rack.Key;
}

const Fixture = ({ rack }: FixtureProps): ReactElement => {
  const form = Form.use({ schema, values: { rack, path: "" } });
  return (
    <Form.Form<typeof schema> {...form}>
      <Serial.PortField path={path.path} label="Port" />
    </Form.Form>
  );
};

const FTDI: serial.ListedPort = {
  path: "/dev/serial/by-id/usb-FTDI_FT232R_USB_UART_A50285BI-if00-port0",
  description: "FT232R USB UART",
};

const TTY_S0: serial.ListedPort = { path: "/dev/ttyS0" };

const renderField = async (rack: rack.Key): Promise<HTMLInputElement> => {
  const { wrapper } = await createConsoleWrapper({ client });
  render(<Fixture rack={rack} />, { wrapper });
  return await screen.findByPlaceholderText<HTMLInputElement>("/dev/ttyUSB0");
};

interface AnsweredField {
  rack: rack.Rack;
  input: HTMLInputElement;
  answered: Promise<void>;
}

/** Renders the field on a running rack whose Driver answers one command. */
const renderAnswered = async (reply: DriverReply): Promise<AnsweredField> => {
  const r = await createRunningRack(client, "serial");
  const { answered } = await createSerialScanDriver(client, r, reply);
  return { rack: r, input: await renderField(r.key), answered };
};

const findButton = (): HTMLElement =>
  screen.getByRole("button", { name: "Find ports" });

const find = async (): Promise<HTMLElement> => {
  await waitFor(() =>
    expect(findButton().getAttribute("aria-disabled")).not.toBe("true"),
  );
  fireEvent.click(findButton());
  return await screen.findByRole("listbox", { name: "Serial ports" });
};

const optionNames = (list: HTMLElement): string[] =>
  within(list)
    .queryAllByRole("option")
    .map((o) => o.textContent);

const expectBlocked = async (reason: string): Promise<void> => {
  await waitFor(() => expect(findButton().getAttribute("aria-disabled")).toBe("true"));
  fireEvent.pointerOver(findButton(), { pointerType: "mouse" });
  expect((await screen.findByRole("tooltip")).textContent).toBe(reason);
  fireEvent.click(findButton());
  await act(async () => {});
  expect(screen.queryByRole("listbox")).toBeNull();
};

describe("Serial.PortField", () => {
  it("should list each port with what is plugged in to it", async () => {
    const { answered } = await renderAnswered(createListPortsReply([FTDI, TTY_S0]));
    const list = await find();
    expect(optionNames(list)).toEqual([`${FTDI.path}${FTDI.description}`, TTY_S0.path]);
    await answered;
  });

  it("should fill the path with the picked port", async () => {
    const { input, answered } = await renderAnswered(
      createListPortsReply([FTDI, TTY_S0]),
    );
    const list = await find();
    fireEvent.mouseDown(within(list).getByText(FTDI.path));
    expect(input.value).toBe(FTDI.path);
    expect(screen.queryByRole("listbox")).toBeNull();
    await answered;
  });

  it("should filter the ports by typed text and keep the text", async () => {
    const { input, answered } = await renderAnswered(
      createListPortsReply([FTDI, TTY_S0]),
    );
    const list = await find();
    fireEvent.change(input, { target: { value: "/dev/tty" } });
    expect(optionNames(list)).toEqual([TTY_S0.path]);
    expect(input.value).toBe("/dev/tty");
    await answered;
  });

  it("should say when the Driver finds no ports", async () => {
    const { rack, answered } = await renderAnswered(createListPortsReply([]));
    const list = await find();
    expect(within(list).getByText("The Driver found no serial ports")).toBeTruthy();
    expect(
      within(list).getByText(
        `Check that the serial adapter is plugged in to ${rack.name} and its driver ` +
          "is installed.",
      ),
    ).toBeTruthy();
    await answered;
  });

  it("should show the reason when the Driver cannot list its ports", async () => {
    const { answered } = await renderAnswered({
      variant: "error",
      message: "Failed to list serial ports",
      description: "failed to read /sys: Permission denied",
    });
    const list = await find();
    expect(within(list).getByText("Failed to list serial ports")).toBeTruthy();
    expect(
      within(list).getByText("failed to read /sys: Permission denied"),
    ).toBeTruthy();
    await answered;
  });

  it("should say when the Driver has no scan task to list ports", async () => {
    const { key, name } = await createRunningRack(client, "serial");
    await renderField(key);
    const list = await find();
    expect(within(list).getByText("This Driver cannot list serial ports")).toBeTruthy();
    expect(
      within(list).getByText(
        `Restart the Driver on ${name}. If that does not help, update it.`,
      ),
    ).toBeTruthy();
  });

  it("should block the list on a Driver without serial, and still take text", async () => {
    const { key, name } = await createRunningRack(client, "modbus");
    const input = await renderField(key);
    await expectBlocked(`${name} does not have Serial enabled`);
    fireEvent.change(input, { target: { value: "/dev/ttyUSB3" } });
    expect(input.value).toBe("/dev/ttyUSB3");
  });

  it("should block the list until a Driver is chosen", async () => {
    // A Driver with serial runs, so the field asks for a choice and not for a Driver.
    await createRunningRack(client, "serial");
    await renderField(0);
    await expectBlocked("Select the Driver to connect from");
  });
});
