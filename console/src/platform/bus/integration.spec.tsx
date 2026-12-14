// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { serial, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Bus } from "@/platform/bus";
import { renderMenuItem } from "@/platform/device/testutil";
import { Session } from "@/session";
import { resolveFocusedTab } from "@/testutil";

const client = createTestClient();

const READ = Bus.createSchemas("serial_read", serial.readConfigZ);
const WRITE = Bus.createSchemas("serial_write", serial.writeConfigZ);

const NETWORK = { icon: <Icon.Serial />, make: "bus_spec" };

describe("Bus.createIntegration", () => {
  it("should return an item that creates each task for one device", () => {
    const { TASK_ITEMS } = Bus.createIntegration({
      prefix: "bus_spec",
      name: "spec",
      network: NETWORK,
      retrieveDevices: async () => await Promise.resolve([]),
      read: READ,
      write: WRITE,
    });
    expect(TASK_ITEMS.map(({ itemKey }) => itemKey)).toEqual([
      "bus_spec.readTask",
      "bus_spec.writeTask",
    ]);
  });

  it("should bind a new task to the one device that retrieveDevices lists", async () => {
    const rack = await client.racks.create({ name: uniqueName("bus_rack") });
    const port = await client.serial.ports.create({
      rack: rack.key,
      name: uniqueName("bus_port"),
      path: "/dev/ttyUSB0",
      line: serial.port.lineZ.parse({}),
    });
    const retrieveDevices = vi.fn(async () => [{ key: port.key, configured: true }]);
    const { TASK_ITEMS } = Bus.createIntegration({
      prefix: "bus_spec",
      name: "spec",
      network: NETWORK,
      retrieveDevices,
      read: READ,
      write: WRITE,
    });
    const [ReadItem] = TASK_ITEMS;
    const { store } = await renderMenuItem(
      <ReadItem deviceKeys={[]} beforeCreate={vi.fn()} />,
      { client },
    );
    const proj = await client.projects.create({ name: uniqueName("proj") });
    store.dispatch(Session.Project.select(proj.key));
    fireEvent.click(await screen.findByText("Create read task"));
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe(task.TYPE_RESOURCE_ID.type);
    const created = await client.tasks.retrieve({ key: tab.resource.key });
    expect(created.config).toMatchObject({ device: port.key });
    expect(retrieveDevices).toHaveBeenCalledWith(expect.anything(), {
      limit: 2,
      rack: undefined,
    });
  });
});
