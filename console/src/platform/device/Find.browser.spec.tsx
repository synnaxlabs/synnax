// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack, status, type task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/platform/device";
import {
  ADAPTER,
  createRunningRack,
  createTestDevice,
  createWarningScanner,
} from "@/platform/device/testutil";
import { findButton, renderModalOpener } from "@/platform/modals/testutil";
import { answerNextCommand, type CommandAnswer } from "@/platform/task/testutil";
import { createStatusConsoleWrapper, UNREACHABLE_STATUS } from "@/testutil";

const client = createTestClient();

const createFound = (
  rack: rack.Key,
  overrides: Partial<Device.Found> = {},
): Device.Found => ({
  key: uniqueName("device"),
  name: uniqueName("device"),
  model: "model",
  rack,
  location: "",
  configured: false,
  connected: false,
  ...overrides,
});

const createHardware = (found: Device.Found[] = []): Device.Hardware => ({
  key: "ethercat",
  name: "Test",
  title: "Test hardware",
  description: "",
  icon: <Icon.Device />,
  make: uniqueName("make"),
  scanType: uniqueName("scan"),
  location: { shape: "plain" },
  checks: [],
  Configure: Device.createConfigure({ icon: <Icon.Device />, adapter: ADAPTER }),
  ListFound: ({ children }) => children(found),
});

describe("Device.useFindModal", () => {
  it("should resolve with the device the user configures", async () => {
    const found: Device.Found[] = [];
    const hardware = createHardware(found);
    const rack = await createRunningRack(client, hardware.key);
    const dev = await createTestDevice(client, { configured: false, rack: rack.key });
    found.push(createFound(rack.key, { key: dev.key, name: dev.name }));
    const { result } = await renderModalOpener(
      Device.useFindModal,
      [{ hardware, rack: rack.key }],
      {
        client,
      },
    );
    await screen.findByText(dev.name);
    fireEvent.click(findButton("Configure"));
    expect(await screen.findByLabelText("Identifier *")).toHaveProperty(
      "placeholder",
      "",
    );
    fireEvent.change(screen.getByLabelText(/^Identifier/), {
      target: { value: "dev" },
    });
    fireEvent.click(findButton("Save"));
    expect(await result()).toBe(dev.key);
  });

  it("should show a warning from the scanner", async () => {
    // The Core creates only the task types it knows.
    const hardware = { ...createHardware(), scanType: "ethercat_scan" };
    const scanner = await createWarningScanner(client, hardware);
    await renderModalOpener(Device.useFindModal, [{ hardware, rack: scanner.rack }], {
      client,
    });
    expect(await screen.findByText("Failed to scan for devices")).toBeTruthy();
    expect(screen.getByText("Cannot open en1 for raw Ethernet access.")).toBeTruthy();
  });

  it("should show that the Driver of the rack is starting", async () => {
    const hardware = createHardware();
    const r = await client.racks.create({
      name: uniqueName("rack"),
      integrations: [hardware.key],
    });
    await client.statuses.set(
      status.create<typeof rack.statusDetailsZ>({
        owner: rack.resourceID(r.key),
        name: r.name,
        variant: "loading",
        message: "Driver is starting",
        description: "The Driver does not take commands yet.",
        details: { running: false },
      }),
    );
    await renderModalOpener(Device.useFindModal, [{ hardware, rack: r.key }], {
      client,
    });
    const message = await screen.findByText("Driver is starting");
    expect(message.querySelector(".lyra-icon--loading")).not.toBeNull();
    expect(screen.getByText("The Driver does not take commands yet.")).toBeTruthy();
  });

  it("should not repeat the last scanner state while the Core is out of reach", async () => {
    const hardware = { ...createHardware(), scanType: "ethercat_scan" };
    const scanner = await createWarningScanner(client, hardware);
    await renderModalOpener(Device.useFindModal, [{ hardware, rack: scanner.rack }], {
      client,
      createWrapper: async (args) =>
        await createStatusConsoleWrapper({ ...args, status: UNREACHABLE_STATUS }),
    });
    expect(await screen.findByText("Status unknown")).toBeTruthy();
    expect(
      screen.getByText(/^The Console cannot reach the Core\. The last status was /),
    ).toBeTruthy();
    expect(screen.queryByText("Failed to scan for devices")).toBeNull();
  });

  it("should show the scan action beside a scanner warning", async () => {
    const hardware: Device.Hardware = {
      ...createHardware(),
      scanType: "ethercat_scan",
      ScanAction: ({ scanner }) => <span>{`Fix ${scanner.name}`}</span>,
    };
    const scanner = await createWarningScanner(client, hardware);
    await renderModalOpener(Device.useFindModal, [{ hardware, rack: scanner.rack }], {
      client,
    });
    expect(await screen.findByText(`Fix ${scanner.name}`)).toBeTruthy();
  });

  it("should show the name that the integration gives a model", async () => {
    const found: Device.Found[] = [];
    const hardware = {
      ...createHardware(found),
      modelNames: { raw_model: "Module" },
    };
    const rack = await createRunningRack(client, hardware.key);
    found.push(createFound(rack.key, { model: "raw_model" }));
    await renderModalOpener(Device.useFindModal, [{ hardware, rack: rack.key }], {
      client,
    });
    expect(await screen.findByText("Module")).toBeTruthy();
    expect(screen.queryByText("raw_model")).toBeNull();
  });

  it("should turn on a disabled scanner", async () => {
    const hardware = { ...createHardware(), scanType: "ethercat_scan" };
    const rack = await createRunningRack(client, hardware.key);
    const scanner = await rack.createTask({
      name: uniqueName("scanner"),
      type: hardware.scanType,
      config: { disabled: true },
      internal: true,
    });
    // A client that did not create the scanner caches it only through the modal.
    await renderModalOpener(Device.useFindModal, [{ hardware, rack: rack.key }], {
      client: createTestClient(),
    });
    await screen.findByText("Scanning is off on this Driver");
    fireEvent.click(findButton("Turn on"));
    await waitFor(async () => {
      const { config } = await createTestClient().tasks.retrieve(scanner.key);
      expect(config).toMatchObject({ disabled: false });
    });
  });

  describe("Scan now", () => {
    const renderScan = async (connected: number, disconnected: number) => {
      const devices: Device.Found[] = [];
      const hardware = { ...createHardware(devices), scanType: "ethercat_scan" };
      const rack = await createRunningRack(client, hardware.key);
      const scanner = await rack.createTask({
        name: uniqueName("scanner"),
        type: hardware.scanType,
        config: {},
        internal: true,
      });
      devices.push(
        ...Array.from({ length: connected }, () =>
          createFound(rack.key, { connected: true }),
        ),
        ...Array.from({ length: disconnected }, () => createFound(rack.key)),
      );
      await renderModalOpener(Device.useFindModal, [{ hardware, rack: rack.key }], {
        client,
      });
      await screen.findByText(devices[0].name);
      await scan(scanner);
      return scanner;
    };

    // The button is disabled until the scanner loads and while a scan runs.
    const findScanNow = async (): Promise<HTMLElement> =>
      await waitFor(() => {
        const b = findButton("Scan now");
        if (b.getAttribute("aria-disabled") === "true")
          throw new Error("Scan now is disabled");
        return b;
      });

    const scan = async (scanner: task.Task, answer: CommandAnswer = {}) => {
      const { answered } = await answerNextCommand(client, scanner, {
        ...answer,
        type: "scan",
      });
      fireEvent.click(await findScanNow());
      await answered;
    };

    it("should say how many devices are connected after a scan", async () => {
      await renderScan(1, 1);
      expect(await screen.findByText("Scan complete")).toBeTruthy();
      expect(screen.getByText("1 Test device connected.")).toBeTruthy();
    });

    it("should say that no device is connected after a scan", async () => {
      await renderScan(0, 1);
      expect(await screen.findByText("Scan complete")).toBeTruthy();
      expect(screen.getByText("No Test devices connected.")).toBeTruthy();
    });

    it("should show code in the description of a failed scan as code", async () => {
      const scanner = await renderScan(1, 0);
      await screen.findByText("Scan complete");
      await scan(scanner, {
        variant: "error",
        message: "Failed to scan",
        description: "Run `nmcli` to check the network.",
      });
      expect((await screen.findByText("nmcli")).tagName).toBe("CODE");
    });

    it("should clear the result of a scan when a later scan fails", async () => {
      const scanner = await renderScan(1, 0);
      await screen.findByText("Scan complete");
      await scan(scanner, { variant: "error", message: "Failed to scan" });
      expect(await screen.findByText("Failed to scan")).toBeTruthy();
      await findScanNow();
      expect(screen.queryByText("Scan complete")).toBeNull();
    });
  });

  it("should list slots in the order of the bus", async () => {
    const found: Device.Found[] = [];
    const hardware: Device.Hardware = {
      ...createHardware(found),
      location: { shape: "slot" },
    };
    const rack = await createRunningRack(client, hardware.key);
    const create = (location: string, configured: boolean) => {
      const dev = createFound(rack.key, { location, configured });
      found.push(dev);
      return dev;
    };
    const tenth = create("eth0.Slot 10", false);
    const first = create("eth0.Slot 1", true);
    const second = create("eth0.Slot 2", false);
    await renderModalOpener(Device.useFindModal, [{ hardware, rack: rack.key }], {
      client,
    });
    await screen.findByText(tenth.name);
    const names = [first, second, tenth].map(({ name }) => name);
    const shown = screen
      .getAllByText((content) => names.includes(content))
      .map((el) => el.textContent);
    expect(shown).toEqual(names);
  });

  it("should show the location of a found device as prose", async () => {
    const found: Device.Found[] = [];
    const hardware = createHardware(found);
    const rack = await createRunningRack(client, hardware.key);
    const dev = createFound(rack.key, { location: "Ethernet 5, slot 3" });
    found.push(dev);
    await renderModalOpener(Device.useFindModal, [{ hardware, rack: rack.key }], {
      client,
    });
    await screen.findByText(dev.name);
    expect(treatment(screen.getByText("Ethernet 5, slot 3"))).toBe("prose");
  });

  it("should say that the rack does not have the integration", async () => {
    const hardware = createHardware();
    const rack = await createRunningRack(client, "opc");
    await renderModalOpener(Device.useFindModal, [{ hardware, rack: rack.key }], {
      client,
    });
    await screen.findByText(`${rack.name} does not have Test enabled`);
  });
});

describe("Device.Find", () => {
  it("should throw for hardware with no ListFound", () => {
    const hardware = { ...createHardware(), ListFound: undefined };
    expect(() =>
      render(<Device.Find hardware={hardware} onConfigure={() => {}} />),
    ).toThrow("Test hardware has no ListFound");
  });
});
