// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, type Synnax, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { Serial } from "@/feature/serial";
import { createPort } from "@/feature/serial/testutil";
import { TCP } from "@/feature/tcp";
import { createServer } from "@/feature/tcp/testutil";
import { UDP } from "@/feature/udp";
import { createSocket } from "@/feature/udp/testutil";
import { WebSocket } from "@/feature/websocket";
import { createServer as createWebSocketServer } from "@/feature/websocket/testutil";
import type { Command } from "@/platform/command";
import type { Task } from "@/platform/task";
import { Session } from "@/session";
import { resolveFocusedTab } from "@/testutil";

const client = createTestClient();

interface Make {
  name: string;
  /** The name of the make inside a sentence. */
  sentenceName: string;
  task: {
    READ_TYPE: string;
    WRITE_TYPE: string;
    INTEGRATION: Task.Integration;
    COMMANDS: Command.Command[];
  };
  createDevice: (client: Synnax, rack: rack.Key) => Promise<{ key: string }>;
}

const MAKES: Make[] = [
  {
    name: "Serial",
    sentenceName: "serial",
    task: Serial.Task,
    createDevice: createPort,
  },
  {
    name: "TCP",
    sentenceName: "TCP",
    task: TCP.Task,
    createDevice: createServer,
  },
  {
    name: "UDP",
    sentenceName: "UDP",
    task: UDP.Task,
    createDevice: createSocket,
  },
  {
    name: "WebSocket",
    sentenceName: "WebSocket",
    task: WebSocket.Task,
    createDevice: createWebSocketServer,
  },
];

const VERBS = ["read", "write"] as const;

describe.each(MAKES)("$name tasks", ({ sentenceName, task: t, createDevice }) => {
  const TYPES = { read: t.READ_TYPE, write: t.WRITE_TYPE };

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

  it.each(VERBS)(
    "should create a %s draft and open its resource tab from the command",
    async (verb) => {
      const command = `Create ${sentenceName} ${verb} task`;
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
      expect(created.type).toBe(TYPES[verb]);
    },
  );

  it("should create a draft from the command while a device of the make exists", async () => {
    const command = `Create ${sentenceName} read task`;
    const r = await client.racks.create({ name: uniqueName("rack") });
    const dev = await createDevice(client, r.key);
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
    const created = await client.tasks.retrieve({ key: tab.resource.key });
    expect(created.type).toBe(t.READ_TYPE);
    // Other specs on the shared Core can hold devices of the make too, so the draft
    // binds this device only when it is the one device of the make. An unbound draft
    // has no device, or an empty one.
    const { device } = created.config as { device?: string };
    expect([undefined, "", dev.key]).toContain(device);
  });
});
