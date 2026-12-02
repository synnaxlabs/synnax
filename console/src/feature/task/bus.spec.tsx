// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type device, type Synnax, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen } from "@testing-library/react";
import type { FC } from "react";
import { describe, expect, it, vi } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { Serial } from "@/feature/serial";
import { createSerialDevice } from "@/feature/serial/testutil";
import { TCP } from "@/feature/tcp";
import { createTCPDevice } from "@/feature/tcp/testutil";
import { UDP } from "@/feature/udp";
import { createUDPDevice } from "@/feature/udp/testutil";
import type { Command } from "@/platform/command";
import type { Device } from "@/platform/device";
import { createDeviceResource, renderMenuItem } from "@/platform/device/testutil";
import type { Task } from "@/platform/task";
import {
  createBaseProps,
  createSelection,
  createState,
} from "@/platform/tree/testutil";
import { Session } from "@/session";
import { createTestStore, resolveFocusedTab } from "@/testutil";

const client = createTestClient();

interface Make {
  name: string;
  command: string;
  task: {
    READ_TYPE: string;
    INTEGRATION: Task.Integration;
    COMMANDS: Command.Command[];
  };
  ContextMenuItems: FC<Device.ContextMenuItemsProps>;
  createDevice: (client: Synnax) => Promise<device.Device>;
}

const MAKES: Make[] = [
  {
    name: "Serial",
    command: "Create serial read task",
    task: Serial.Task,
    ContextMenuItems: Serial.ContextMenuItems,
    createDevice: createSerialDevice,
  },
  {
    name: "TCP",
    command: "Create TCP read task",
    task: TCP.Task,
    ContextMenuItems: TCP.ContextMenuItems,
    createDevice: createTCPDevice,
  },
  {
    name: "UDP",
    command: "Create UDP read task",
    task: UDP.Task,
    ContextMenuItems: UDP.ContextMenuItems,
    createDevice: createUDPDevice,
  },
];

describe.each(MAKES)(
  "$name read task",
  ({ command, task: t, ContextMenuItems, createDevice }) => {
    it("should find the bound channels and fields of the enabled entries", () => {
      const plotChannels = t.INTEGRATION.plotChannels?.[t.READ_TYPE];
      assertDefined(plotChannels, "read tasks have no channels to plot");
      const entry = (disabled: boolean, ...channels: number[][]) => ({
        key: uuid.create(),
        disabled,
        icd: uuid.create(),
        messages: channels.map((keys) => ({
          message: uuid.create(),
          bindings: keys.map((channel) => ({ field: uuid.create(), channel })),
        })),
      });
      const read = entry(false, [1, 0], [2]);
      const plotted = plotChannels({
        entries: [read, entry(true, [3]), entry(false, [4])],
      });
      expect(plotted.map(({ channel }) => channel)).toEqual([1, 0, 2, 4]);
      expect(plotted[2].field).toEqual({
        icd: read.icd,
        message: read.messages[1].message,
        key: read.messages[1].bindings[0].field,
      });
    });

    it("should create a read draft and open its resource tab from the command", async () => {
      const proj = await client.projects.create({ name: uniqueName("proj") });
      const { store, openCommandPalette, selectCommand } = await renderPalette({
        commands: t.COMMANDS,
        client,
      });
      store.dispatch(Session.Project.select(proj.key));
      await openCommandPalette(command);
      await selectCommand(command);
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource.type).toBe(task.TYPE_RESOURCE_ID.type);
      const created = await client.tasks.retrieve({ key: tab.resource.key });
      expect(created.type).toBe(t.READ_TYPE);
    });

    it("should create a read task draft bound to the device from its menu", async () => {
      const dev = await createDevice(client);
      const resource = createDeviceResource(dev);
      const { store } = await renderMenuItem(
        <ContextMenuItems
          {...createBaseProps({ client, store: await createTestStore() })}
          selection={createSelection({ ids: [resource.id] })}
          state={createState([resource])}
          onConfigure={vi.fn()}
        />,
        { client },
      );
      const proj = await client.projects.create({ name: uniqueName("proj") });
      store.dispatch(Session.Project.select(proj.key));
      fireEvent.click(await screen.findByText("Create read task"));
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource.type).toBe(task.TYPE_RESOURCE_ID.type);
      const read = await client.tasks.retrieve({ key: tab.resource.key });
      expect(read.type).toBe(t.READ_TYPE);
      expect(read.config).toMatchObject({ device: dev.key });
    });
  },
);
