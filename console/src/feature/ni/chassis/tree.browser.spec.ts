// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni } from "@synnaxlabs/client";
import { createTestClient, failRequests } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { NI } from "@/feature/ni";
import { findLastButton, findLastEnabledButton } from "@/platform/modals/testutil";
import { createResource, renderTreeContextMenu } from "@/platform/tree/testutil";

const client = createTestClient();

describe("NI chassis context menu", async () => {
  const rack = await client.racks.create({ name: uniqueName("ni_rack") });

  const createChassis = async (): Promise<ni.chassis.Chassis> =>
    await client.ni.chassis.create({
      rack: rack.key,
      name: uniqueName("ni_chassis"),
      resourceName: id.create(),
      model: "cDAQ-9178",
    });

  const createModule = async (chassis: ni.chassis.Key): Promise<ni.device.Device> =>
    await client.ni.devices.create({
      rack: rack.key,
      chassis,
      name: uniqueName("ni_mod"),
      resourceName: id.create(),
      model: "NI 9205",
    });

  const openDelete = async (...chassis: ni.chassis.Chassis[]): Promise<void> => {
    const { ContextMenu } = NI.Chassis.TREE_ITEMS.ni_chassis;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: chassis.map(({ key, name }) =>
        createResource(ni.chassis.resourceID(key), name),
      ),
    });
    fireEvent.click(await screen.findByText("Delete"));
  };

  const createReadTask = async (device: ni.device.Key): Promise<string> => {
    const { name } = await rack.createTask(
      {
        name: uniqueName("read"),
        type: NI.Task.ANALOG_READ_TYPE,
        config: NI.Task.ANALOG_READ_SCHEMAS.config.parse({
          channels: [{ ...NI.Task.createAIChannel(), device, port: 0 }],
        }),
      },
      NI.Task.ANALOG_READ_SCHEMAS,
    );
    return name;
  };

  const expectDeleteDisabled = (): void =>
    expect(findLastButton("Delete").getAttribute("aria-disabled")).toBe("true");

  it("should name the tasks that use a module in place of a delete", async () => {
    const chassis = await createChassis();
    await createModule(chassis.key);
    const used = await createModule(chassis.key);
    const name = await createReadTask(used.key);
    await openDelete(chassis);
    await screen.findByText(`${chassis.name} is in use`);
    await screen.findByText(name);
    expectDeleteDisabled();
  });

  it("should name the tasks that use a module of one of several chassis", async () => {
    const chassis = [await createChassis(), await createChassis()];
    await createModule(chassis[0].key);
    const used = await createModule(chassis[1].key);
    const name = await createReadTask(used.key);
    await openDelete(...chassis);
    await screen.findByText("Some of these devices are in use");
    await screen.findByText(name);
    expectDeleteDisabled();
  });

  it("should say why it cannot find the modules and offer no delete", async () => {
    const chassis = await createChassis();
    failRequests(client, "/ni/device/retrieve", new Error("module lookup failed"));
    await openDelete(chassis);
    await screen.findByText("Failed to retrieve NI devices: module lookup failed");
    expectDeleteDisabled();
  });

  it("should delete a chassis with modules that no task uses", async () => {
    const chassis = await createChassis();
    const module = await createModule(chassis.key);
    await openDelete(chassis);
    await screen.findByText(`Are you sure you want to delete ${chassis.name}?`);
    await screen.findByText("Deleting a chassis also deletes the devices it holds.");
    fireEvent.click(await findLastEnabledButton("Delete"));
    await waitFor(async () =>
      expect(
        await client.ni.devices.retrieve({ where: { key: { eq: module.key } } }),
      ).toEqual([]),
    );
  });

  it("should delete chassis that hold no devices", async () => {
    const chassis = [await createChassis(), await createChassis()];
    await openDelete(...chassis);
    await screen.findByText("Are you sure you want to delete 2 devices?");
    fireEvent.click(await findLastEnabledButton("Delete"));
    await waitFor(async () =>
      expect(
        await client.ni.chassis.retrieve({
          where: { key: { in: chassis.map(({ key }) => key) } },
        }),
      ).toEqual([]),
    );
  });
});
