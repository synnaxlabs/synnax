// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type can, type rack } from "@synnaxlabs/client";
import {
  createCANScanDriver,
  createListInterfacesReply,
  createTestClient,
  type DriverReply,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { createRunningRack } from "@/platform/device/testutil";
import { pressEscape, renderModalOpener } from "@/platform/modals/testutil";

const client = createTestClient();

const PCAN: can.Interface = {
  adapter: { backend: "socketcan", interface: "can0" },
  product: "PCAN-USB FD",
  serial: "0042",
};

const CAN0: can.Interface = { adapter: { backend: "socketcan", interface: "can0" } };

const VCAN0: can.Interface = { adapter: { backend: "socketcan", interface: "vcan0" } };

interface Driver {
  rack: rack.Rack;
  /** Resolves once the Driver answers. */
  answered: Promise<void>;
}

/** Stands in for the Driver of a new running rack with CAN. */
const createDriver = async (reply: DriverReply): Promise<Driver> => {
  const r = await createRunningRack(client, CAN.Bus.INTEGRATION_KEY);
  return { rack: r, ...(await createCANScanDriver(client, r, reply)) };
};

/** Opens the connect form on the rack, and returns the interface input. */
const openForm = async (rack?: rack.Key): Promise<HTMLInputElement> => {
  await renderModalOpener(CAN.Bus.useConnectModal, [rack == null ? {} : { rack }], {
    client,
  });
  return await screen.findByPlaceholderText<HTMLInputElement>("can0");
};

const findButton = (): HTMLElement =>
  screen.getByRole("button", { name: "Find interfaces" });

const findList = async (): Promise<HTMLElement> =>
  await screen.findByRole("listbox", { name: "CAN interfaces" });

const findOptions = async (): Promise<HTMLElement[]> =>
  await within(await findList()).findAllByRole("option");

const optionNames = (options: HTMLElement[]): string[] =>
  options.map((o) => o.textContent);

const expectBlocked = async (reason: string): Promise<void> => {
  await waitFor(() => expect(findButton().getAttribute("aria-disabled")).toBe("true"));
  fireEvent.pointerOver(findButton(), { pointerType: "mouse" });
  expect((await screen.findByRole("tooltip")).textContent).toBe(reason);
  fireEvent.click(findButton());
  fireEvent.keyDown(screen.getByPlaceholderText("can0"), { key: "ArrowDown" });
  await act(async () => {});
  expect(screen.queryByRole("listbox")).toBeNull();
};

describe("CAN.Bus.useConnectModal interface list", () => {
  it("should list the interfaces that the Driver finds", async () => {
    const driver = await createDriver(createListInterfacesReply([CAN0, VCAN0]));
    await openForm(driver.rack.key);
    fireEvent.click(findButton());
    expect(optionNames(await findOptions())).toEqual(["can0", "vcan0"]);
    await driver.answered;
  });

  it("should show the product and serial of an interface after its name, muted", async () => {
    const driver = await createDriver(createListInterfacesReply([PCAN, VCAN0]));
    await openForm(driver.rack.key);
    fireEvent.click(findButton());
    const [pcan, vcan] = await findOptions();
    const name = within(pcan).getByText("can0");
    const preview = within(pcan).getByText("PCAN-USB FD · SN 0042");
    expect(getComputedStyle(preview).color).not.toBe(getComputedStyle(name).color);
    expect(vcan.textContent).toBe("vcan0");
    await driver.answered;
  });

  it("should fill the interface with the one picked by mouse", async () => {
    const driver = await createDriver(createListInterfacesReply([CAN0, VCAN0]));
    const input = await openForm(driver.rack.key);
    fireEvent.click(findButton());
    const [, vcan] = await findOptions();
    fireEvent.mouseDown(vcan);
    expect(input.value).toBe("vcan0");
    expect(screen.queryByRole("listbox")).toBeNull();
    await driver.answered;
  });

  it("should open the list with ArrowDown, move with the arrow keys, and pick with Enter", async () => {
    const driver = await createDriver(createListInterfacesReply([CAN0, VCAN0]));
    const input = await openForm(driver.rack.key);
    input.focus();
    fireEvent.keyDown(input, { key: "ArrowDown" });
    const options = await findOptions();
    const selected = (): boolean[] =>
      options.map((o) => o.getAttribute("aria-selected") === "true");
    expect(selected()).toEqual([false, false]);
    fireEvent.keyDown(input, { key: "ArrowDown" });
    fireEvent.keyDown(input, { key: "ArrowDown" });
    expect(selected()).toEqual([false, true]);
    fireEvent.keyDown(input, { key: "ArrowUp" });
    expect(selected()).toEqual([true, false]);
    fireEvent.keyDown(input, { key: "Enter" });
    expect(input.value).toBe("can0");
    expect(screen.queryByRole("listbox")).toBeNull();
    await driver.answered;
  });

  it("should close the list on Escape and keep the dialog open", async () => {
    const driver = await createDriver(createListInterfacesReply([CAN0]));
    await openForm(driver.rack.key);
    fireEvent.click(findButton());
    await findOptions();
    await pressEscape();
    expect(screen.queryByRole("listbox")).toBeNull();
    expect(screen.queryByPlaceholderText("Bus name")).not.toBeNull();
    await pressEscape();
    await waitFor(() => expect(screen.queryByPlaceholderText("Bus name")).toBeNull());
    await driver.answered;
  });

  it("should list every interface until text is typed, then filter by it", async () => {
    const driver = await createDriver(createListInterfacesReply([CAN0, VCAN0]));
    const input = await openForm(driver.rack.key);
    fireEvent.change(input, { target: { value: "can9" } });
    expect(screen.queryByRole("listbox")).toBeNull();
    fireEvent.click(findButton());
    expect(optionNames(await findOptions())).toEqual(["can0", "vcan0"]);
    fireEvent.change(input, { target: { value: "V" } });
    await waitFor(async () =>
      expect(optionNames(await findOptions())).toEqual(["vcan0"]),
    );
    await driver.answered;
  });

  it("should say when the Driver finds no interfaces", async () => {
    const driver = await createDriver(createListInterfacesReply([]));
    await openForm(driver.rack.key);
    fireEvent.click(findButton());
    const list = await findList();
    expect(
      await within(list).findByText("The Driver found no CAN interfaces"),
    ).toBeTruthy();
    expect(
      within(list).getByText(`Plug the adapter in to ${driver.rack.name}.`),
    ).toBeTruthy();
    await driver.answered;
  });

  it("should say when the Driver has no scan task to list interfaces", async () => {
    const r = await createRunningRack(client, CAN.Bus.INTEGRATION_KEY);
    await openForm(r.key);
    fireEvent.click(findButton());
    const list = await findList();
    expect(
      await within(list).findByText("This Driver cannot list CAN interfaces"),
    ).toBeTruthy();
    expect(within(list).getByText(`Update the Driver on ${r.name}.`)).toBeTruthy();
  });

  it("should show the reason when the Driver fails to list interfaces", async () => {
    const driver = await createDriver({
      variant: "error",
      message: "Failed to list CAN interfaces",
      description: "failed to list the network interfaces: Permission denied",
    });
    await openForm(driver.rack.key);
    fireEvent.click(findButton());
    const list = await findList();
    expect(await within(list).findByText("Failed to list CAN interfaces")).toBeTruthy();
    expect(
      within(list).getByText(
        "failed to list the network interfaces: Permission denied",
      ),
    ).toBeTruthy();
    await driver.answered;
  });

  it("should block the list while the Driver of the form is not running", async () => {
    const r = await client.racks.create({
      name: uniqueName("rack"),
      integrations: [CAN.Bus.INTEGRATION_KEY],
    });
    await openForm(r.key);
    await expectBlocked("Driver not running");
  });

  it("should block the list on a Driver without CAN", async () => {
    const r = await createRunningRack(client, "modbus");
    await openForm(r.key);
    await expectBlocked(`${r.name} does not have CAN enabled`);
  });

  it("should block the list until a Driver is chosen", async () => {
    // With two Drivers that can run CAN, the form chooses none.
    await createRunningRack(client, CAN.Bus.INTEGRATION_KEY);
    await createRunningRack(client, CAN.Bus.INTEGRATION_KEY);
    await openForm();
    await expectBlocked("Select the Driver to connect from");
  });
});
