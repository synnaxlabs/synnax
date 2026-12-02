// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type device, icd, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { Serial } from "@/feature/serial";
import { createSerialDevice } from "@/feature/serial/testutil";
import { TCP } from "@/feature/tcp";
import { createTCPDevice } from "@/feature/tcp/testutil";
import { UDP } from "@/feature/udp";
import { createUDPDevice } from "@/feature/udp/testutil";
import type { Bus } from "@/platform/bus";
import { ICD } from "@/platform/icd";
import { createEntry } from "@/platform/icd/testutil";
import type { Task } from "@/platform/task";
import {
  awaitEditableForm,
  deployAndAwaitTask,
  findListButton,
  preloadForms,
  renderTaskFormTab,
} from "@/platform/task/testutil";

interface Make {
  name: string;
  task: { FORMS: Task.Forms; READ_TYPE: string; READ_SCHEMAS: Bus.ReadSchemas };
  deviceSchemas: device.DeviceSchemas<
    z.ZodType<Bus.Properties>,
    z.ZodType<string>,
    z.ZodType<string>
  >;
  createDevice: (client: Synnax) => Promise<device.Device>;
}

const MAKES: Make[] = [
  {
    name: "Serial",
    task: Serial.Task,
    deviceSchemas: Serial.Device.SCHEMAS,
    createDevice: createSerialDevice,
  },
  {
    name: "TCP",
    task: TCP.Task,
    deviceSchemas: TCP.Device.SCHEMAS,
    createDevice: createTCPDevice,
  },
  {
    name: "UDP",
    task: UDP.Task,
    deviceSchemas: UDP.Device.SCHEMAS,
    createDevice: createUDPDevice,
  },
];

for (const { task } of MAKES) preloadForms(task.FORMS);

const client = createTestClient();

const TEXT = icd.textPayloadZ.parse({
  format: "text",
  fields: [
    icd.delimitedTextFieldZ.parse({ name: "temperature", encoding: "delimited" }),
  ],
});

describe.each(MAKES)(
  "$name read task form",
  ({ task, deviceSchemas, createDevice }) => {
    const { FORMS, READ_SCHEMAS, READ_TYPE } = task;

    /** Renders the form of a draft read task on the device with key device. */
    const renderDraft = async (device: string, entries: icd.ReadEntry[] = []) => {
      const draft = await client.tasks.create(
        {
          name: "read task",
          type: READ_TYPE,
          config: READ_SCHEMAS.config.parse({ device, entries }),
        },
        READ_SCHEMAS,
      );
      const rendered = await renderTaskFormTab(FORMS[READ_TYPE], {
        client,
        taskKey: draft.key,
      });
      return { ...rendered, key: draft.key };
    };

    /** Renders the form of a draft task that reads entries from a new device. */
    const renderRead = async (entries: icd.ReadEntry[] = []) => {
      const dev = await createDevice(client);
      const rendered = await renderDraft(dev.key, entries);
      await awaitEditableForm();
      return { ...rendered, dev };
    };

    it("should ask for a device while the task has none", async () => {
      await createDevice(client);
      await renderDraft("");
      await screen.findByText("No device selected");
    });

    it("should add an entry that reads a message of an ICD named after the device", async () => {
      const { dev, key } = await renderRead();
      fireEvent.click(await findListButton("Add entry"));
      await screen.findByRole("treeitem", { name: new RegExp(dev.name) });
      const { config } = await waitFor(async () => {
        const tsk = await client.tasks.retrieve({ key, schemas: READ_SCHEMAS });
        expect(tsk.config.entries).toHaveLength(1);
        return tsk;
      });
      expect((await client.icds.retrieve(config.entries[0].icd)).name).toBe(dev.name);
    });

    it("should deploy to the rack of the device with channels named after it", async () => {
      const { container, dev, key } = await renderRead([
        await createEntry(client, TEXT),
      ]);
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const deployed = await deployAndAwaitTask(client, container, key, READ_SCHEMAS);
      expect(deployed.rack).toBe(dev.rack);
      const [binding] = deployed.config.entries[0].messages[0].bindings;
      expect((await client.channels.retrieve(binding.channel)).name).toBe(
        `${dev.name}_1_temperature`,
      );
      const { properties } = await client.devices.retrieve({
        key: dev.key,
        schemas: deviceSchemas,
      });
      const stored =
        properties.read[
          ICD.Stored.key(
            deployed.config.entries[0].key,
            deployed.config.entries[0].messages[0].message,
          )
        ];
      expect(Object.values(stored.channels)).toContain(binding.channel);
    });
  },
);
