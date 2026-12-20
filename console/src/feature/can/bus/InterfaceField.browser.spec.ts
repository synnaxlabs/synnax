// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can, type rack, status, task } from "@synnaxlabs/client";
import {
  createCANScanDriver,
  createListInterfacesReply,
  createTestClient,
  type DriverReply,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { CAN } from "@/feature/can";
import { createRunningRack } from "@/platform/device/testutil";
import { pressEscape, renderModalOpener } from "@/platform/modals/testutil";
import { answerCommand, awaitCommand } from "@/platform/task/testutil";
import { queryIcon } from "@/testutil";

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

interface ManualDriver {
  rack: rack.Rack;
  /** Resolves with the next list command that the form sends. */
  nextCommand: () => Promise<task.Command>;
  /** Answers the command, and resolves once the client receives the answer. */
  answer: (cmd: task.Command, interfaces: can.Interface[]) => Promise<void>;
}

/** Stands in for a Driver that answers each command when the spec says. */
const createManualDriver = async (): Promise<ManualDriver> => {
  const r = await createRunningRack(client, CAN.Bus.INTEGRATION_KEY);
  const scanner = await r.createTask({
    name: "CAN Scanner",
    type: can.SCAN_TYPE,
    config: {},
    internal: true,
  });
  const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
  onTestFinished(() => streamer.close());
  return {
    rack: r,
    nextCommand: async () => await awaitCommand(streamer, scanner.key),
    answer: async (cmd, interfaces) => {
      const received = new Promise<void>((resolve) =>
        onTestFinished(
          client.statuses.onWrite((s, { local }) => {
            const { data } = task
              .statusDetailsZ()
              .pick({ cmd: true })
              .safeParse(status.detailsOf(s));
            if (!local && data?.cmd === cmd.key) resolve();
          }),
        ),
      );
      await act(async () => {
        await answerCommand(
          client,
          scanner,
          cmd,
          createListInterfacesReply(interfaces),
        );
        await received;
      });
    },
  };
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

  it("should spin the button and show no list until the Driver answers", async () => {
    const driver = await createManualDriver();
    await openForm(driver.rack.key);
    fireEvent.click(findButton());
    const cmd = await driver.nextCommand();
    expect(queryIcon(findButton(), "loading")).not.toBeNull();
    expect(screen.queryByRole("listbox")).toBeNull();
    await driver.answer(cmd, [CAN0]);
    expect(optionNames(await findOptions())).toEqual(["can0"]);
    expect(queryIcon(findButton(), "loading")).toBeNull();
  });

  it("should keep the newest list when an older command gets its answer late", async () => {
    const driver = await createManualDriver();
    const input = await openForm(driver.rack.key);
    input.focus();
    fireEvent.keyDown(input, { key: "ArrowDown" });
    const older = await driver.nextCommand();
    await pressEscape();
    fireEvent.keyDown(input, { key: "ArrowDown" });
    const newer = await driver.nextCommand();
    await driver.answer(newer, [CAN0]);
    expect(optionNames(await findOptions())).toEqual(["can0"]);
    await driver.answer(older, [VCAN0]);
    expect(optionNames(await findOptions())).toEqual(["can0"]);
  });

  it("should scroll a long list to the interface that the arrow keys highlight", async () => {
    const interfaces = Array.from({ length: 12 }, (_, i): can.Interface => ({
      adapter: { backend: "socketcan", interface: `vcan${i}` },
    }));
    const driver = await createDriver(createListInterfacesReply(interfaces));
    const input = await openForm(driver.rack.key);
    fireEvent.click(findButton());
    const options = await findOptions();
    expect(optionNames(options)).toEqual(interfaces.map((i) => i.adapter.interface));
    const list = await findList();
    const hiddenBelow = (): boolean =>
      options[11].getBoundingClientRect().top >= list.getBoundingClientRect().bottom;
    expect(hiddenBelow()).toBe(true);
    fireEvent.keyDown(input, { key: "ArrowUp" });
    expect(options[11].getAttribute("aria-selected")).toBe("true");
    expect(hiddenBelow()).toBe(false);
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
      within(list).getByText(
        `Check that the CAN adapter is plugged in to ${driver.rack.name} and its kernel driver is loaded.`,
      ),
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
    expect(
      within(list).getByText(
        `Restart the Driver on ${r.name}. If that does not help, update it.`,
      ),
    ).toBeTruthy();
  });

  it("should show the reason when the Driver fails to list interfaces", async () => {
    const driver = await createDriver({
      variant: "error",
      message: "Failed to list CAN interfaces",
      description: "failed to read `/sys/class/net`: Permission denied",
    });
    await openForm(driver.rack.key);
    fireEvent.click(findButton());
    const list = await findList();
    expect(await within(list).findByText("Failed to list CAN interfaces")).toBeTruthy();
    expect(list.textContent).toContain(
      "failed to read /sys/class/net: Permission denied",
    );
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
