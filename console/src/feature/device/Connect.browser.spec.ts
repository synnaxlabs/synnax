// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/feature/device";
import { EtherCAT } from "@/feature/ethercat";
import {
  createBusSlave,
  createMaster,
  STATUS_ENTRY,
} from "@/feature/ethercat/testutil";
import { LabJack } from "@/feature/labjack";
import { NI } from "@/feature/ni";
import { createRunningRack } from "@/platform/device/testutil";
import { findButton, renderModalOpener } from "@/platform/modals/testutil";
import {
  answerNextCommand,
  createTaskStatus,
  reportTaskRunning,
} from "@/platform/task/testutil";
import { createStatusConsoleWrapper, UNREACHABLE_STATUS } from "@/testutil";

const client = createTestClient();

const open = async (params: Device.ConnectModalParams = {}) =>
  await renderModalOpener(Device.useConnectModal, [params], { client });

const createLabJackDevice = async (rackKey: rack.Key) =>
  await client.labjack.devices.create({
    rack: rackKey,
    name: uniqueName("t7"),
    serial: Math.floor(Math.random() * 400_000) * 10_000 + 7,
    connection: "LJM_ctUSB",
    model: "t7",
    ports: { model: "t7" },
  });

describe("Device.useConnectModal", () => {
  describe("picker", () => {
    it("should tell every entry that the scoped Driver is not running", async () => {
      const rack = await client.racks.create({
        name: uniqueName("rack"),
        integrations: ["opc"],
      });
      await open({ rack: rack.key });
      const reasons = await screen.findAllByText("Driver not running");
      // LabJack lists from its typed device table, outside INTEGRATIONS.
      expect(reasons).toHaveLength(Device.INTEGRATIONS.length + 1);
    });

    it("should not call the Driver stopped while the Core is out of reach", async () => {
      const rack = await client.racks.create({
        name: uniqueName("rack"),
        integrations: ["opc"],
      });
      await renderModalOpener(Device.useConnectModal, [{ rack: rack.key }], {
        client,
        createWrapper: async (args) =>
          await createStatusConsoleWrapper({ ...args, status: UNREACHABLE_STATUS }),
      });
      const reasons = await screen.findAllByText("Driver status unknown");
      expect(reasons).toHaveLength(Device.INTEGRATIONS.length + 1);
      expect(screen.queryByText("Driver not running")).toBeNull();
    });

    it("should name only the integrations the scoped Driver does not run", async () => {
      const rack = await createRunningRack(client, "opc");
      await open({ rack: rack.key });
      await screen.findByText(`${rack.name} does not have NI enabled`);
      expect(
        screen.queryByText(`${rack.name} does not have OPC UA enabled`),
      ).toBeNull();
    });

    it("should draw the logo of each integration in the text color", async () => {
      await open();
      const logo = async (title: string): Promise<string | undefined> =>
        (await screen.findByText(title)).closest("button")?.querySelector("svg")?.style
          .color;
      expect(await logo("NI hardware")).toEqual("");
      expect(await logo("LabJack hardware")).toEqual("");
    });

    it("should open a connect form at the scoped rack, then go back", async () => {
      const rack = await createRunningRack(client, "opc");
      await open({ rack: rack.key });
      fireEvent.click(await screen.findByText("OPC UA server"));
      await screen.findByText(rack.name);
      fireEvent.click(findButton("Back"));
      expect(await screen.findByText("Connect by address")).toBeTruthy();
    });
  });

  describe("find", () => {
    it("should list only the scoped rack's hardware and configure it in place", async () => {
      const scoped = await createRunningRack(client, LabJack.Device.INTEGRATION_KEY);
      const other = await createRunningRack(client, LabJack.Device.INTEGRATION_KEY);
      const found = await createLabJackDevice(scoped.key);
      const hidden = await createLabJackDevice(other.key);
      await open({ integration: LabJack.Device.INTEGRATION_KEY, rack: scoped.key });
      await screen.findByText(found.name);
      expect(screen.queryByText(hidden.name)).toBeNull();
      expect(screen.queryByText(other.name)).toBeNull();
      fireEvent.click(findButton("Configure"));
      await screen.findByDisplayValue(found.name);
      fireEvent.click(findButton("Back"));
      expect(await screen.findByText(found.name)).toBeTruthy();
    });

    it("should configure a found EtherCAT slave in the EtherCAT form", async () => {
      const rack = await createRunningRack(client, EtherCAT.Device.HARDWARE.key);
      const found = await createBusSlave(client, await createMaster(client, rack.key), {
        identifier: "",
        pdos: { inputs: [STATUS_ENTRY], outputs: [] },
      });
      await open({ integration: EtherCAT.Device.HARDWARE.key, rack: rack.key });
      await screen.findByText(found.name);
      await act(async () => fireEvent.click(findButton("Configure")));
      expect(await screen.findByText("General")).toBeTruthy();
      expect(findButton("Save and create read task")).toBeTruthy();
      fireEvent.click(findButton("Back"));
      expect(await screen.findByText(found.name)).toBeTruthy();
    });

    it("should explain a scoped Driver that does not run the integration", async () => {
      const rack = await createRunningRack(client, "opc");
      await open({ integration: "ni", rack: rack.key });
      expect(
        await screen.findByText(`${rack.name} does not have NI enabled`),
      ).toBeTruthy();
    });

    it("should turn on a scanner that is off", async () => {
      const rack = await createRunningRack(client, "ni");
      const scanner = await rack.createTask({
        name: uniqueName("ni_scan"),
        type: NI.Device.HARDWARE.scanType,
        config: { disabled: true },
      });
      await open({ integration: "ni", rack: rack.key });
      await screen.findByText("Scanning is off on this Driver");
      const { answered } = await answerNextCommand(client, scanner, { type: "start" });
      fireEvent.click(findButton("Turn on"));
      await answered;
      await waitFor(() =>
        expect(screen.queryByText("Scanning is off on this Driver")).toBeNull(),
      );
      const updated = await client.tasks.retrieve({ key: scanner.key });
      expect(updated.config).toMatchObject({ disabled: false });
    });

    it("should show a scanner that still runs as on", async () => {
      const rack = await createRunningRack(client, "ni");
      const scanner = await rack.createTask({
        name: uniqueName("ni_scan"),
        type: NI.Device.HARDWARE.scanType,
        config: { disabled: true },
      });
      await reportTaskRunning(client, scanner);
      await open({ integration: "ni", rack: rack.key });
      await screen.findByText("Looking for NI hardware");
      expect(screen.queryByText("Scanning is off on this Driver")).toBeNull();
    });

    it("should show a scanner that its Driver did not start as off", async () => {
      const rack = await createRunningRack(client, "ni");
      const scanner = await rack.createTask({
        name: uniqueName("ni_scan"),
        type: NI.Device.HARDWARE.scanType,
        config: { disabled: true },
      });
      await open({ integration: "ni", rack: rack.key });
      await screen.findByText("Scanning is off on this Driver");
      const { answered } = await answerNextCommand(client, scanner, {
        type: "start",
        variant: "error",
        message: "Failed to configure task",
      });
      fireEvent.click(findButton("Turn on"));
      await answered;
      await waitFor(async () => {
        const updated = await client.tasks.retrieve({ key: scanner.key });
        expect(updated.config).toMatchObject({ disabled: true });
      });
      expect(await screen.findByText("Scanning is off on this Driver")).toBeTruthy();
    });

    it("should show why a scanner failed", async () => {
      const rack = await createRunningRack(client, "ni");
      const scanner = await rack.createTask({
        name: uniqueName("ni_scan"),
        type: NI.Device.HARDWARE.scanType,
        config: {},
      });
      await client.statuses.set(
        createTaskStatus({
          owner: task.resourceID(scanner.key),
          variant: "error",
          message: "Failed to start scan task",
          description: "NI-DAQmx not found",
          details: { rack: rack.key },
        }),
      );
      await open({ integration: "ni", rack: rack.key });
      await screen.findByText("Failed to start scan task");
      expect(screen.getByText("NI-DAQmx not found")).toBeTruthy();
      expect(screen.queryByText("Looking for NI hardware")).toBeNull();
    });
  });
});
