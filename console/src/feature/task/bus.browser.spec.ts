// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type bus, icd, type rack, type Synnax, type task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeSpan } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Serial } from "@/feature/serial";
import { createPort, createPortRack } from "@/feature/serial/testutil";
import { TCP } from "@/feature/tcp";
import { createServer } from "@/feature/tcp/testutil";
import { UDP } from "@/feature/udp";
import { createSocket } from "@/feature/udp/testutil";
import { WebSocket } from "@/feature/websocket";
import { createServer as createWebSocketServer } from "@/feature/websocket/testutil";
import type { Bus } from "@/platform/bus";
import { ICD } from "@/platform/icd";
import {
  createEntry,
  createICDReaderClient,
  createTarget,
  pickMessageFormat,
  pickNewMessage,
  retrieveNames,
  typeCycle,
} from "@/platform/icd/testutil";
import type { Task } from "@/platform/task";
import {
  awaitEditableForm,
  clickListButton,
  deployAndAwaitTask,
  expectRedeployTooltip,
  findDetailsButton,
  findDetailsPane,
  findListButton,
  preloadForms,
  renderTaskFormTab,
  reportTaskRunning,
} from "@/platform/task/testutil";

interface Make {
  name: string;
  task: {
    FORMS: Task.Forms;
    READ_TYPE: string;
    READ_SCHEMAS: Bus.ReadSchemas;
    WRITE_TYPE: string;
    WRITE_SCHEMAS: Bus.WriteSchemas;
  };
  /** Reads the channels that deploys keep on a device of the make. */
  /** What the Console calls the device in a sentence. */
  noun: string;
  channels: Pick<Bus.ChannelStore<unknown>, "retrieve">;
  createDevice: (
    client: Synnax,
  ) => Promise<{ key: string; name: string; rack: rack.Key }>;
}

const MAKES: Make[] = [
  {
    name: "Serial",
    task: Serial.Task,
    noun: "port",
    channels: Serial.Port.CHANNELS,
    createDevice: async (client) =>
      await createPort(client, (await createPortRack(client)).key),
  },
  {
    name: "TCP",
    task: TCP.Task,
    noun: "server",
    channels: TCP.Server.CHANNELS,
    createDevice: async (client) =>
      await createServer(
        client,
        (await client.racks.create({ name: uniqueName("tcp_rack") })).key,
      ),
  },
  {
    name: "UDP",
    task: UDP.Task,
    noun: "socket",
    channels: {
      retrieve: async (client, key) => {
        const { name, rack, reads, writes } = await client.udp.sockets.retrieve({
          key,
        });
        const write = Object.fromEntries(
          Object.entries(writes).map(([k, { channel }]) => [k, channel]),
        );
        return { key, name, rack, read: reads, write };
      },
    },
    createDevice: createSocket,
  },
  {
    name: "WebSocket",
    task: WebSocket.Task,
    noun: "server",
    channels: WebSocket.Server.CHANNELS,
    createDevice: async (client) =>
      await createWebSocketServer(
        client,
        (await client.racks.create({ name: uniqueName("websocket_rack") })).key,
      ),
  },
];

await Promise.all(MAKES.map(async ({ task }) => await preloadForms(task.FORMS)));

const client = createTestClient();

const TEXT = icd.textPayloadZ.parse({
  format: "text",
  fields: [
    icd.delimitedTextFieldZ.parse({ name: "temperature", encoding: "delimited" }),
  ],
});

describe.each(MAKES)(
  "$name read task form",
  ({ task, noun, channels, createDevice }) => {
    const { FORMS, READ_SCHEMAS, READ_TYPE } = task;

    /** Renders, as the user of as, the form of a draft read task on device, if any. */
    const renderDraft = async (
      device: string | undefined,
      entries: bus.ReadEntry[] = [],
      as: Synnax = client,
    ) => {
      const draft = await client.tasks.create(
        {
          name: "read task",
          type: READ_TYPE,
          config: READ_SCHEMAS.config.parse({ device, entries }),
        },
        READ_SCHEMAS,
      );
      const rendered = await renderTaskFormTab(FORMS[READ_TYPE], {
        client: as,
        taskKey: draft.key,
      });
      return { ...rendered, key: draft.key };
    };

    /**
     * Renders, as the user of as, the form of a draft task that reads entries from a
     * new device.
     */
    const renderRead = async (entries: bus.ReadEntry[] = [], as: Synnax = client) => {
      const dev = await createDevice(client);
      const rendered = await renderDraft(dev.key, entries, as);
      await awaitEditableForm();
      return { ...rendered, dev };
    };

    it("should ask for a device while the task has none", async () => {
      await createDevice(client);
      await renderDraft(undefined);
      await screen.findByText("No device selected");
    });

    it("should add an entry that reads a message of an ICD named after the device", async () => {
      const { dev, key } = await renderRead();
      await clickListButton("Add entry");
      await screen.findByRole("treeitem", { name: new RegExp(dev.name) });
      const { config } = await waitFor(async () => {
        const tsk = await client.tasks.retrieve({ key, schemas: READ_SCHEMAS });
        expect(tsk.config.entries).toHaveLength(1);
        return tsk;
      });
      expect((await client.icds.retrieve(config.entries[0].icd)).name).toBe(dev.name);
    });

    it("should refuse to add an entry when the user cannot update the ICD of the entries", async () => {
      const entry = await createEntry(client, TEXT);
      const { key } = await renderRead([entry], await createICDReaderClient(client));
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const add = await findListButton("Add entry");
      expect(add.getAttribute("aria-disabled")).toBe("true");
      fireEvent.pointerOver(add, { pointerType: "mouse" });
      const ic = await client.icds.retrieve(entry.icd);
      expect((await screen.findByRole("tooltip")).textContent).toBe(
        `New messages go to ${ic.name}, which you cannot edit`,
      );
      fireEvent.click(add);
      const { config } = await client.tasks.retrieve({ key, schemas: READ_SCHEMAS });
      expect(config.entries).toHaveLength(1);
      expect((await client.icds.retrieve(entry.icd)).messages).toEqual(ic.messages);
    });

    it("should name the device and the ICD of each entry in the redeploy tooltip", async () => {
      const first = await createEntry(client, TEXT);
      const second = await createEntry(client, TEXT);
      const { dev, key } = await renderRead([first, second]);
      const [a, b] = await retrieveNames(client, [first.icd, second.icd]);
      await reportTaskRunning(client, await client.tasks.retrieve({ key }), "stale");
      await expectRedeployTooltip(
        `This task, the ${noun} ${dev.name}, or the ICDs ${a} and ${b} changed since deploy. Redeploy to apply.`,
      );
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
      const { read } = await channels.retrieve(client, dev.key);
      const stored =
        read[
          ICD.Stored.key(
            deployed.config.entries[0].key,
            deployed.config.entries[0].messages[0].message,
          )
        ];
      expect(Object.values(stored.channels)).toContain(binding.channel);
    });
  },
);

/** @returns a binary payload of one unsigned byte, valve. */
const createValve = (): icd.Payload =>
  icd.binaryPayloadZ.parse({
    format: "binary",
    fields: [
      icd.binaryFieldZ.parse({
        name: "valve",
        kind: "unsigned",
        startBit: 0,
        bitLength: 8,
      }),
    ],
  });

/** A period of 250ms, in nanoseconds. */
const PERIOD = Number(TimeSpan.milliseconds(250).valueOf());

/** @returns the channel of each channel binding of target. */
const boundChannels = ({ message }: bus.WriteTarget): number[] =>
  message.bindings.flatMap((b) => (b.type === "channel" ? [b.channel] : []));

describe.each(MAKES)(
  "$name write task form",
  ({ task: t, noun, channels, createDevice }) => {
    const { FORMS, WRITE_SCHEMAS, WRITE_TYPE } = t;

    const retrieveTargets = async (key: task.Key) =>
      (await client.tasks.retrieve({ key, schemas: WRITE_SCHEMAS })).config.targets;

    /**
     * Renders, as the user of as, the form of a draft task that sends targets to a new
     * device.
     */
    const renderWrite = async (
      targets: bus.WriteTarget[] = [],
      as: Synnax = client,
    ) => {
      const dev = await createDevice(client);
      const draft = await client.tasks.create(
        {
          name: "write task",
          type: WRITE_TYPE,
          config: WRITE_SCHEMAS.config.parse({ device: dev.key, targets }),
        },
        WRITE_SCHEMAS,
      );
      const rendered = await renderTaskFormTab(FORMS[WRITE_TYPE], {
        client: as,
        taskKey: draft.key,
      });
      await awaitEditableForm();
      return { ...rendered, dev, key: draft.key };
    };

    const deployWrite = async (container: HTMLElement, key: task.Key) =>
      (await deployAndAwaitTask(client, container, key, WRITE_SCHEMAS)).config.targets;

    const retrieveWrite = async (key: string) =>
      (await channels.retrieve(client, key)).write;

    /** Adds a target in the form and waits for the tree to show it. */
    const addTarget = async () => {
      await clickListButton("Add target");
      await screen.findByRole("treeitem", { name: /^BINARY\s*Message 1/ });
    };

    /** Selects the target that sends Message 1. */
    const selectTarget = async () =>
      fireEvent.click(
        await screen.findByRole("treeitem", { name: /^BINARY\s*Message 1/ }),
      );

    it("should add a target that sends a new message of an ICD named after the device", async () => {
      const { dev, key } = await renderWrite();
      await addTarget();
      const [target] = await waitFor(async () => {
        const targets = await retrieveTargets(key);
        expect(targets).toHaveLength(1);
        return targets;
      });
      expect((await client.icds.retrieve(target.icd)).name).toBe(dev.name);
    });

    it("should keep the panes and focus the tree on the new target after an add that makes an ICD", async () => {
      await renderWrite();
      const pane = await findDetailsPane();
      await addTarget();
      expect(await findDetailsPane()).toBe(pane);
      await waitFor(() =>
        expect(document.activeElement).toBe(screen.getByRole("tree")),
      );
      const item = screen.getByRole("treeitem", { name: /^BINARY\s*Message 1/ });
      expect(item.getAttribute("aria-selected")).toBe("true");
    });

    it("should name the device and the ICD of each target in the redeploy tooltip", async () => {
      const first = await createTarget(client, createValve());
      const second = await createTarget(client, createValve());
      const { dev, key } = await renderWrite([first, second]);
      const [a, b] = await retrieveNames(client, [first.icd, second.icd]);
      await reportTaskRunning(client, await client.tasks.retrieve({ key }), "stale");
      await expectRedeployTooltip(
        `This task, the ${noun} ${dev.name}, or the ICDs ${a} and ${b} changed since deploy. Redeploy to apply.`,
      );
    });

    it("should refuse to add a target when the user cannot update the ICD of the targets", async () => {
      const target = await createTarget(client, createValve());
      const { key } = await renderWrite([target], await createICDReaderClient(client));
      await screen.findByRole("treeitem", { name: /^BINARY\s*Message 1/ });
      const add = await findListButton("Add target");
      expect(add.getAttribute("aria-disabled")).toBe("true");
      fireEvent.pointerOver(add, { pointerType: "mouse" });
      const ic = await client.icds.retrieve(target.icd);
      expect((await screen.findByRole("tooltip")).textContent).toBe(
        `New messages go to ${ic.name}, which you cannot edit`,
      );
      fireEvent.click(add);
      expect(await retrieveTargets(key)).toHaveLength(1);
      expect((await client.icds.retrieve(target.icd)).messages).toEqual(ic.messages);
    });

    it("should give a field added to a new target a command channel that the device keeps", async () => {
      const { container, dev, key } = await renderWrite();
      await addTarget();
      fireEvent.click(await findDetailsButton("Add field"));
      await waitFor(async () =>
        expect((await retrieveTargets(key))[0].message.bindings).toMatchObject([
          { type: "channel", channel: 0 },
        ]),
      );
      const [deployed] = await deployWrite(container, key);
      const [binding] = deployed.message.bindings;
      if (binding.type !== "channel") throw new Error("expected a channel binding");
      expect((await client.channels.retrieve(binding.channel)).name).toMatch(
        new RegExp(`^${dev.name}_1_\\w+_cmd$`),
      );
      expect(await retrieveWrite(dev.key)).toEqual({
        [`${deployed.key}#${binding.field}`]: binding.channel,
      });
    });

    it("should set the period of a target to the cycle time of a message it picks", async () => {
      const message = icd.messageZ.parse({
        name: uniqueName("command"),
        payload: createValve(),
        cycleTime: TimeSpan.milliseconds(250),
      });
      const ic = await client.icds.create({
        name: uniqueName("icd"),
        messages: [message],
      });
      const { key } = await renderWrite([await createTarget(client, createValve())]);
      await selectTarget();
      await pickMessageFormat("Message 1", message.name, ic.name);
      await waitFor(async () =>
        expect(await retrieveTargets(key)).toMatchObject([
          { icd: ic.key, message: { message: message.key }, period: PERIOD },
        ]),
      );
    });

    it("should remove the empty message that a new target made when it sends a new message of another format", async () => {
      const { key } = await renderWrite();
      await addTarget();
      await pickNewMessage("Message 1", "New text message");
      await waitFor(async () => {
        const [target] = await retrieveTargets(key);
        const { messages } = await client.icds.retrieve(target.icd);
        expect(messages.map(({ payload }) => payload.format)).toEqual(["text"]);
        expect(target.message.message).toBe(messages[0].key);
      });
    });

    it("should remove the empty message that a new target made when it picks a message of another ICD", async () => {
      const message = icd.messageZ.parse({
        name: uniqueName("command"),
        payload: createValve(),
      });
      const ic = await client.icds.create({
        name: uniqueName("icd"),
        messages: [message],
      });
      const { key } = await renderWrite();
      await addTarget();
      const [{ icd: home }] = await waitFor(async () => {
        const targets = await retrieveTargets(key);
        expect(targets).toHaveLength(1);
        return targets;
      });
      await pickMessageFormat("Message 1", message.name, ic.name);
      await waitFor(async () => {
        expect((await retrieveTargets(key))[0].icd).toBe(ic.key);
        expect((await client.icds.retrieve(home)).messages).toEqual([]);
      });
    });

    it("should store a period typed alone in milliseconds as nanoseconds", async () => {
      const { key } = await renderWrite([await createTarget(client, createValve())]);
      await selectTarget();
      await typeCycle("Period", "250");
      await waitFor(async () =>
        expect((await retrieveTargets(key))[0].period).toBe(PERIOD),
      );
    });

    it("should remove the period that its text clears", async () => {
      const { key } = await renderWrite([
        await createTarget(client, createValve(), { period: PERIOD }),
      ]);
      await selectTarget();
      await typeCycle("Period", "");
      await waitFor(async () =>
        expect((await retrieveTargets(key))[0].period).toBeUndefined(),
      );
    });

    it("should show the period that the Core sent when the form opens", async () => {
      await renderWrite([
        await createTarget(client, createValve(), { period: PERIOD }),
      ]);
      await selectTarget();
      const period = await screen.findByLabelText<HTMLInputElement>("Period");
      expect(period.value).toBe("250ms");
    });

    it("should refuse a period past the largest time span", async () => {
      const { key } = await renderWrite([
        await createTarget(client, createValve(), { period: PERIOD }),
      ]);
      await selectTarget();
      const input = await screen.findByLabelText("Period");
      fireEvent.focus(input);
      fireEvent.change(input, { target: { value: "3000000h" } });
      expect(await screen.findByText("Period is too long")).toBeTruthy();
      fireEvent.blur(input);
      expect((await retrieveTargets(key))[0].period).toBe(PERIOD);
    });

    it("should give a disabled target no command channels on deploy", async () => {
      const on = await createTarget(client, createValve());
      const off = await createTarget(client, createValve(), { disabled: true });
      const { container, dev, key } = await renderWrite([on, off]);
      await waitFor(() =>
        expect(screen.getAllByRole("treeitem", { name: /^BINARY/ })).toHaveLength(2),
      );
      const [[sent], [skipped]] = (await deployWrite(container, key)).map(
        boundChannels,
      );
      expect(sent).not.toBe(0);
      expect(skipped).toBe(0);
      expect(await retrieveWrite(dev.key)).toEqual({
        [`${on.key}#${on.message.bindings[0].field}`]: sent,
      });
    });
  },
);
