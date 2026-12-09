// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack as rackClient, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/platform/device";
import {
  createRunningRack,
  createTestDevice,
  createWarningScanner,
  TEST_ADAPTER,
} from "@/platform/device/testutil";
import { findButton, renderModalOpener } from "@/platform/modals/testutil";
import { answerNextCommand, type CommandAnswer } from "@/platform/task/testutil";

const client = createTestClient();

/** Builds a found device on the rack with a unique key and name. */
const createFound = (
  rack: rackClient.Key,
  overrides: Partial<Device.Found> = {},
): Device.Found => ({
  key: uniqueName("device"),
  name: uniqueName("device"),
  model: "model",
  rack,
  location: "dev1",
  configured: false,
  connected: false,
  ...overrides,
});

const createHardware = (found: Device.Found[] = []): Device.Hardware => ({
  key: uniqueName("integration"),
  name: "Test",
  title: "Test hardware",
  description: "",
  icon: <Icon.Device />,
  make: uniqueName("make"),
  scanType: uniqueName("scan"),
  location: { shape: "plain" },
  checks: [],
  Configure: Device.createConfigure({ icon: <Icon.Device />, adapter: TEST_ADAPTER }),
  ListFound: ({ children }) => children(found),
});

describe("Device.useFindModal", () => {
  it("should resolve with the device the user configures", async () => {
    const found: Device.Found[] = [];
    const hardware = createHardware(found);
    const rack = await createRunningRack(client, hardware.key);
    const dev = await createTestDevice(client, { configured: false, rack: rack.key });
    found.push(createFound(rack.key, { key: dev.key, name: dev.name }));
    const { result } = await renderModalOpener(Device.useFindModal, [{ hardware }], {
      client,
    });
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
    await createWarningScanner(client, hardware);
    await renderModalOpener(Device.useFindModal, [{ hardware }], { client });
    expect(await screen.findByText("Failed to scan for devices")).toBeTruthy();
    expect(screen.getByText("Cannot open en1 for raw Ethernet access.")).toBeTruthy();
  });

  it("should show the scan action beside a scanner warning", async () => {
    const hardware: Device.Hardware = {
      ...createHardware(),
      scanType: "ethercat_scan",
      ScanAction: ({ scanner }) => <span>{`Fix ${scanner.name}`}</span>,
    };
    const scanner = await createWarningScanner(client, hardware);
    await renderModalOpener(Device.useFindModal, [{ hardware }], { client });
    expect(await screen.findByText(`Fix ${scanner.name}`)).toBeTruthy();
  });

  it("should show the name that the integration gives a model", async () => {
    const found: Device.Found[] = [];
    const hardware = { ...createHardware(found), modelNames: { raw_model: "Module" } };
    const rack = await createRunningRack(client, hardware.key);
    found.push(createFound(rack.key, { model: "raw_model" }));
    await renderModalOpener(Device.useFindModal, [{ hardware }], { client });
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
    await renderModalOpener(Device.useFindModal, [{ hardware }], {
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
      const found: Device.Found[] = [];
      const hardware = { ...createHardware(found), scanType: "ethercat_scan" };
      const rack = await createRunningRack(client, hardware.key);
      const scanner = await rack.createTask({
        name: uniqueName("scanner"),
        type: hardware.scanType,
        config: {},
        internal: true,
      });
      const devices = [
        ...Array.from({ length: connected }, () =>
          createFound(rack.key, { configured: true, connected: true }),
        ),
        ...Array.from({ length: disconnected }, () =>
          createFound(rack.key, { configured: true }),
        ),
      ];
      found.push(...devices);
      await renderModalOpener(Device.useFindModal, [{ hardware }], { client });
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
    const tenth = createFound(rack.key, { location: "eth0.Slot 10" });
    const first = createFound(rack.key, { location: "eth0.Slot 1", configured: true });
    const second = createFound(rack.key, { location: "eth0.Slot 2" });
    found.push(tenth, first, second);
    await renderModalOpener(Device.useFindModal, [{ hardware }], { client });
    await screen.findByText(tenth.name);
    const names = [first, second, tenth].map(({ name }) => name);
    const shown = screen
      .getAllByText((content) => names.includes(content))
      .map((el) => el.textContent);
    expect(shown).toEqual(names);
  });

  it("should say the integration is off when a running Driver does not have it", async () => {
    const hardware = createHardware();
    await createRunningRack(client, uniqueName("integration"));
    await renderModalOpener(Device.useFindModal, [{ hardware }], { client });
    await screen.findByText("Your Driver is running, but Test is off");
  });
});
