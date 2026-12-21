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

const LEAF: can.Interface = {
  adapter: { backend: "kvaser", ean: "73-30130-01424-4", serial: 21728, interface: 0 },
  product: "Kvaser Leaf v3",
  serial: "21728",
};

/** One interface of a Kvaser adapter that has two. */
const createHybrid = (index: number): can.Interface => ({
  adapter: {
    backend: "kvaser",
    ean: "73-30130-00965-3",
    serial: 10042,
    interface: index,
  },
  product: "Kvaser Hybrid 2xCAN/LIN",
  serial: "10042",
});

/** One interface of a gs_usb adapter. */
const createGsUSB = (index: number): can.Interface => ({
  adapter: { backend: "gs_usb", serial: "0042002F3033510D35323839", interface: index },
  product: "candleLight USB to CAN adapter",
  serial: "0042002F3033510D35323839",
});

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

/** Opens the connect form on a stored bus, and returns the input that shows text. */
const openStored = async (
  rack: rack.Key,
  { adapter }: can.Interface,
  text: string,
): Promise<HTMLInputElement> => {
  const { key } = await client.can.buses.create({
    rack,
    name: uniqueName("can_bus"),
    adapter,
  });
  await renderModalOpener(CAN.Bus.useConnectModal, [{ deviceKey: key }], { client });
  return await screen.findByDisplayValue<HTMLInputElement>(text);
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
        `Check that the CAN adapter is plugged in to ${driver.rack.name} and its driver is installed.`,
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

  it("should show the reason when the Driver does not answer with a list", async () => {
    const driver = await createDriver({
      variant: "error",
      message: "Failed to execute command",
      description: "The task does not accept the command.",
    });
    await openForm(driver.rack.key);
    fireEvent.click(findButton());
    const list = await findList();
    expect(await within(list).findByText("Failed to list CAN interfaces")).toBeTruthy();
    expect(
      within(list).getByText(
        "Failed to execute command. The task does not accept the command.",
      ),
    ).toBeTruthy();
    await driver.answered;
  });

  describe("when a backend fails to list", () => {
    const KVASER_FAILURE: can.ListFailure = {
      backend: "kvaser",
      message: "The host has no CANlib.",
    };
    const GS_USB_FAILURE: can.ListFailure = {
      backend: "gs_usb",
      message: "The host has no WinUSB driver for an adapter.",
    };

    it("should show the reason of each backend when no interface is found", async () => {
      const driver = await createDriver(
        createListInterfacesReply([], [KVASER_FAILURE, GS_USB_FAILURE]),
      );
      await openForm(driver.rack.key);
      fireEvent.click(findButton());
      const list = await findList();
      expect(
        await within(list).findByText("Failed to list all Kvaser interfaces"),
      ).toBeTruthy();
      expect(within(list).getByText(KVASER_FAILURE.message)).toBeTruthy();
      expect(
        within(list).getByText("Failed to list all gs_usb interfaces"),
      ).toBeTruthy();
      expect(within(list).getByText(GS_USB_FAILURE.message)).toBeTruthy();
      expect(within(list).queryAllByRole("option")).toEqual([]);
      await driver.answered;
    });

    it("should show the same reason once for each adapter that has it", async () => {
      const failure: can.ListFailure = {
        backend: "gs_usb",
        message: "CANable2 has no USB serial number, so a bus cannot use it.",
      };
      const driver = await createDriver(
        createListInterfacesReply([], [failure, failure]),
      );
      await openForm(driver.rack.key);
      fireEvent.click(findButton());
      const list = await findList();
      expect(await within(list).findAllByText(failure.message)).toHaveLength(2);
      await driver.answered;
    });

    it("should list the interfaces of the other backends without the reason", async () => {
      const driver = await createDriver(
        createListInterfacesReply([createGsUSB(0)], [KVASER_FAILURE]),
      );
      await openForm(driver.rack.key);
      fireEvent.click(findButton());
      expect(await findOptions()).toHaveLength(1);
      expect(within(await findList()).queryByText(KVASER_FAILURE.message)).toBeNull();
      await driver.answered;
    });

    it("should show the reason beside the interfaces when the bus has its backend", async () => {
      const driver = await createDriver(
        createListInterfacesReply([createGsUSB(0)], [KVASER_FAILURE]),
      );
      const input = await openStored(driver.rack.key, LEAF, "Kvaser · SN 21728 · CH 1");
      await waitFor(() => expect(input.disabled).toBe(false));
      fireEvent.click(input);
      expect(await findOptions()).toHaveLength(1);
      expect(within(await findList()).getByText(KVASER_FAILURE.message)).toBeTruthy();
      await driver.answered;
    });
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

  describe("with a gs_usb adapter", () => {
    it("should show the product and serial of the picked interface", async () => {
      const driver = await createDriver(createListInterfacesReply([createGsUSB(0)]));
      const input = await openForm(driver.rack.key);
      fireEvent.click(findButton());
      const [found] = await findOptions();
      expect(found.textContent).toBe(
        "candleLight USB to CAN adapterSN 0042002F3033510D35323839",
      );
      fireEvent.mouseDown(found);
      expect(input.value).toBe(
        "candleLight USB to CAN adapter · SN 0042002F3033510D35323839",
      );
      expect(input.readOnly).toBe(true);
      expect(screen.getByText("gs_usb")).toBeTruthy();
      await driver.answered;
    });

    it("should number the interfaces of an adapter that has two, from 1", async () => {
      const driver = await createDriver(
        createListInterfacesReply([createGsUSB(0), createGsUSB(1)]),
      );
      await openForm(driver.rack.key);
      fireEvent.click(findButton());
      await findOptions();
      const details = [1, 2].map((ch) =>
        screen.getByText(`SN 0042002F3033510D35323839 · CH ${ch}`),
      );
      // The number comes last, so a text that does not fit hides it.
      details.forEach((d) => expect(d.scrollWidth).toBeLessThanOrEqual(d.clientWidth));
      await driver.answered;
    });

    it("should list two adapters that have one serial number", async () => {
      const driver = await createDriver(
        createListInterfacesReply([createGsUSB(0), createGsUSB(0)]),
      );
      await openForm(driver.rack.key);
      fireEvent.click(findButton());
      expect(await findOptions()).toHaveLength(2);
      await driver.answered;
    });
  });

  describe("with a Kvaser adapter", () => {
    it("should show the product and serial of the picked interface", async () => {
      const driver = await createDriver(createListInterfacesReply([LEAF]));
      const input = await openForm(driver.rack.key);
      fireEvent.click(findButton());
      const [leaf] = await findOptions();
      expect(within(leaf).getByText("Kvaser Leaf v3")).toBeTruthy();
      expect(within(leaf).getByText("SN 21728")).toBeTruthy();
      fireEvent.mouseDown(leaf);
      expect(input.value).toBe("Kvaser Leaf v3 · SN 21728");
      expect(screen.getByText("Kvaser")).toBeTruthy();
      await driver.answered;
    });

    it("should number the interfaces of an adapter that has two, from 1", async () => {
      const driver = await createDriver(
        createListInterfacesReply([LEAF, createHybrid(0), createHybrid(1)]),
      );
      const input = await openForm(driver.rack.key);
      fireEvent.click(findButton());
      const options = await findOptions();
      expect(optionNames(options)).toEqual([
        "Kvaser Leaf v3SN 21728",
        "Kvaser Hybrid 2xCAN/LINSN 10042 · CH 1",
        "Kvaser Hybrid 2xCAN/LINSN 10042 · CH 2",
      ]);
      fireEvent.mouseDown(options[2]);
      expect(input.value).toBe("Kvaser Hybrid 2xCAN/LIN · SN 10042 · CH 2");
      await driver.answered;
    });

    it("should tell virtual interfaces apart by their numbers", async () => {
      const interfaces = [0, 1].map((index): can.Interface => ({
        adapter: {
          backend: "kvaser",
          ean: "00-00000-00000-0",
          serial: 0,
          interface: index,
        },
        product: "Kvaser Virtual CAN Driver",
      }));
      const driver = await createDriver(createListInterfacesReply(interfaces));
      await openForm(driver.rack.key);
      fireEvent.click(findButton());
      expect(optionNames(await findOptions())).toEqual([
        "Kvaser Virtual CAN DriverCH 1",
        "Kvaser Virtual CAN DriverCH 2",
      ]);
      await driver.answered;
    });

    it("should refuse typed text, and open the list on a click", async () => {
      const driver = await createDriver(createListInterfacesReply([LEAF]));
      const input = await openStored(driver.rack.key, LEAF, "Kvaser · SN 21728 · CH 1");
      expect(input.readOnly).toBe(true);
      await waitFor(() => expect(input.disabled).toBe(false));
      fireEvent.click(input);
      expect(optionNames(await findOptions())).toEqual(["Kvaser Leaf v3SN 21728"]);
      await driver.answered;
    });

    it("should name a stored interface by its product once the Driver lists it", async () => {
      const driver = await createManualDriver();
      const stored = "Kvaser · SN 10042 · CH 2";
      const input = await openStored(driver.rack.key, createHybrid(1), stored);
      await waitFor(() => expect(input.disabled).toBe(false));
      fireEvent.click(input);
      const first = await driver.nextCommand();
      expect(input.value).toBe(stored);
      await driver.answer(first, [createHybrid(0), createHybrid(1)]);
      const named = "Kvaser Hybrid 2xCAN/LIN · SN 10042 · CH 2";
      expect(input.value).toBe(named);
      fireEvent.click(findButton());
      const second = await driver.nextCommand();
      expect(input.value).toBe(named);
      await driver.answer(second, [LEAF]);
      expect(input.value).toBe(stored);
    });

    it("should keep the newest name when an older command gets its answer late", async () => {
      const driver = await createManualDriver();
      const stored = "Kvaser · SN 10042 · CH 2";
      const input = await openStored(driver.rack.key, createHybrid(1), stored);
      await waitFor(() => expect(input.disabled).toBe(false));
      input.focus();
      fireEvent.click(input);
      const older = await driver.nextCommand();
      await pressEscape();
      fireEvent.click(input);
      const newer = await driver.nextCommand();
      await driver.answer(newer, [createHybrid(0), createHybrid(1)]);
      const named = "Kvaser Hybrid 2xCAN/LIN · SN 10042 · CH 2";
      expect(input.value).toBe(named);
      await driver.answer(older, [LEAF]);
      expect(input.value).toBe(named);
    });

    it("should let the person type again after a SocketCAN interface is picked", async () => {
      const driver = await createDriver(createListInterfacesReply([CAN0]));
      const input = await openStored(driver.rack.key, LEAF, "Kvaser · SN 21728 · CH 1");
      await waitFor(() => expect(input.disabled).toBe(false));
      fireEvent.click(input);
      const [can0] = await findOptions();
      fireEvent.mouseDown(can0);
      expect(input.value).toBe("can0");
      fireEvent.change(input, { target: { value: "can1" } });
      expect(input.value).toBe("can1");
      expect(screen.getByText("SocketCAN")).toBeTruthy();
      await driver.answered;
    });

    it("should block the field while the Driver of the form is not running", async () => {
      const r = await client.racks.create({
        name: uniqueName("rack"),
        integrations: [CAN.Bus.INTEGRATION_KEY],
      });
      const input = await openStored(r.key, LEAF, "Kvaser · SN 21728 · CH 1");
      await waitFor(() => expect(input.disabled).toBe(true));
    });
  });
});
