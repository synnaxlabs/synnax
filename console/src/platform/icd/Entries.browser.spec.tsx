// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd, serial, type Synnax, type task } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
} from "@synnaxlabs/client/testutil";
import { DataType } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { z } from "zod";

import { ICD } from "@/platform/icd";
import { createEntry } from "@/platform/icd/testutil";
import { Task } from "@/platform/task";
import {
  awaitEditableForm,
  findDetailsPane,
  findListButton,
  renderTaskFormTab,
} from "@/platform/task/testutil";

// The Core keeps the config of a known task type only, so the entries are serial ones.
const schemas = {
  type: z.literal("serial_read"),
  config: serial.readConfigZ,
  statusData: z.object({ running: z.boolean() }).nullish(),
};

const client = createTestClient();

interface Rendered {
  key: task.Key;
  /** The name of the device of the entries, unique to the test. */
  device: string;
}

interface RenderEntriesOptions {
  /** The client of the user that renders the form, when not the one that saves it. */
  as?: Synnax;
  entries?: icd.ReadEntry[];
  device?: string;
  /** The channels that the device stores for each message. */
  stored?: Task.StoredChannels["read"];
}

/** Renders the entries of a new draft task. */
const renderEntries = async ({
  as,
  entries = [],
  device = uniqueName("port"),
  stored = {},
}: RenderEntriesOptions = {}): Promise<Rendered> => {
  const Form = () => (
    <ICD.Entries device={{ name: device, properties: { read: stored } }} />
  );
  const Renderer = Task.wrapForm<typeof schemas>({
    Form,
    schemas,
    deployConfigZ: schemas.config,
    type: "serial_read",
    onConfigure: async (_client, config) => [config, 0],
  });
  const draft = await client.tasks.create(
    {
      name: uniqueName("task"),
      type: "serial_read",
      config: schemas.config.parse({ entries }),
    },
    schemas,
  );
  await renderTaskFormTab(Renderer, { client, as, taskKey: draft.key });
  // A preview never turns editable.
  if (as == null) await awaitEditableForm();
  return { key: draft.key, device };
};

const retrieveEntries = async (key: task.Key): Promise<icd.ReadEntry[]> =>
  (await client.tasks.retrieve({ key, schemas })).config.entries;

/** @returns the entries of the task, once it holds count of them. */
const awaitEntries = async (key: task.Key, count: number): Promise<icd.ReadEntry[]> =>
  await waitFor(async () => {
    const entries = await retrieveEntries(key);
    expect(entries).toHaveLength(count);
    return entries;
  });

/** Adds an entry, and waits for the tree to show it under the name of its ICD. */
const addEntry = async (icdName: string): Promise<HTMLElement> => {
  const count = screen.queryAllByRole("treeitem", { name: new RegExp(icdName) }).length;
  fireEvent.click(await findListButton("Add entry"));
  return await waitFor(() => {
    const items = screen.getAllByRole("treeitem", { name: new RegExp(icdName) });
    expect(items).toHaveLength(count + 1);
    return items[count];
  });
};

/** @returns the new channel mark of the tree item of the field with name, or null. */
const newMark = (name: string): HTMLElement | null =>
  within(screen.getByRole("treeitem", { name: new RegExp(`^${name}`) })).queryByRole(
    "img",
    { name: "New channel" },
  );

/** @returns entry with no channel bound, as after its fields are turned off and on. */
const clearBindings = (entry: icd.ReadEntry): icd.ReadEntry => ({
  ...entry,
  messages: entry.messages.map((read) => ({
    ...read,
    bindings: read.bindings.map((b) => ({ ...b, channel: 0 })),
  })),
});

const TEMPERATURE = icd.textPayloadZ.parse({
  format: "text",
  fields: [
    icd.delimitedTextFieldZ.parse({ name: "temperature", encoding: "delimited" }),
  ],
});

describe("ICD.Entries", () => {
  it("should add an entry that reads a new binary message of an ICD named after the device", async () => {
    const { key, device } = await renderEntries();
    const item = await addEntry(device);
    within(item).getByText("BINARY");
    const [entry] = await awaitEntries(key, 1);
    const { name, messages } = await client.icds.retrieve(entry.icd);
    expect(name).toBe(device);
    expect(messages.map((m) => [m.name, m.payload.format])).toEqual([
      ["Message 1", "binary"],
    ]);
    expect(entry.messages).toEqual([{ message: messages[0].key, bindings: [] }]);
  });

  it("should add the message of a later entry to the ICD of the first", async () => {
    const { key, device } = await renderEntries();
    await addEntry(device);
    await addEntry(device);
    const [first, second] = await awaitEntries(key, 2);
    expect(second.icd).toBe(first.icd);
    await waitFor(async () =>
      expect(
        (await client.icds.retrieve(first.icd)).messages.map(({ name }) => name),
      ).toEqual(["Message 1", "Message 2"]),
    );
  });

  it("should add an entry that reads a message of the format the other entries read", async () => {
    const text = icd.textPayloadZ.parse({ format: "text" });
    const { key } = await renderEntries({ entries: [await createEntry(client, text)] });
    fireEvent.click(await findListButton("Add entry"));
    const [, entry] = await awaitEntries(key, 2);
    const { messages } = await client.icds.retrieve(entry.icd);
    expect(
      messages.find(({ key }) => key === entry.messages[0].message)?.payload.format,
    ).toBe("text");
  });

  it("should add an entry in the format of the enabled entries before a disabled one", async () => {
    const text = icd.textPayloadZ.parse({ format: "text" });
    const binary = icd.binaryPayloadZ.parse({ format: "binary" });
    const { key } = await renderEntries({
      entries: [
        await createEntry(client, text, { disabled: true }),
        await createEntry(client, binary),
      ],
    });
    fireEvent.click(await findListButton("Add entry"));
    const [, , entry] = await awaitEntries(key, 3);
    const { messages } = await client.icds.retrieve(entry.icd);
    expect(
      messages.find(({ key }) => key === entry.messages[0].message)?.payload.format,
    ).toBe("binary");
  });

  it("should add an entry that reads a JSON message with the match rule of the other entries", async () => {
    const json = icd.jsonPayloadZ.parse({
      format: "json",
      match: { type: "integer", pointer: "/id", value: "3" },
    });
    const { key } = await renderEntries({ entries: [await createEntry(client, json)] });
    fireEvent.click(await findListButton("Add entry"));
    const [, entry] = await awaitEntries(key, 2);
    await waitFor(async () => {
      const { messages } = await client.icds.retrieve(entry.icd);
      const added = messages.find(({ key }) => key === entry.messages[0].message);
      expect(added?.payload).toEqual({
        format: "json",
        match: { type: "integer", pointer: "/id", value: "0" },
        fields: [],
      });
    });
  });

  it("should add a message in the format of the other entries to an entry that reads no message its ICD holds", async () => {
    const reading = await createEntry(
      client,
      icd.binaryPayloadZ.parse({ format: "binary" }),
    );
    const gone = icd.readEntryZ.parse({ icd: reading.icd, messages: [] });
    const { key } = await renderEntries({ entries: [reading, gone] });
    const { name } = await client.icds.retrieve(reading.icd);
    const items = await screen.findAllByRole("treeitem", { name: new RegExp(name) });
    fireEvent.contextMenu(items[items.length - 1]);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Add message" }));
    await waitFor(async () => {
      const [, entry] = await retrieveEntries(key);
      expect(entry.messages).toHaveLength(1);
      const { messages } = await client.icds.retrieve(entry.icd);
      const added = messages.find(({ key }) => key === entry.messages[0].message);
      expect(added?.payload.format).toBe("binary");
    });
  });

  it("should add a message with the match rule of the other entries to an entry that reads no message its ICD holds", async () => {
    const reading = await createEntry(
      client,
      icd.jsonPayloadZ.parse({
        format: "json",
        match: { type: "integer", pointer: "/id", value: "3" },
      }),
    );
    const gone = icd.readEntryZ.parse({ icd: reading.icd, messages: [] });
    const { key } = await renderEntries({ entries: [reading, gone] });
    const { name } = await client.icds.retrieve(reading.icd);
    const items = await screen.findAllByRole("treeitem", { name: new RegExp(name) });
    fireEvent.contextMenu(items[items.length - 1]);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Add message" }));
    await waitFor(async () => {
      const [, entry] = await retrieveEntries(key);
      expect(entry.messages).toHaveLength(1);
      const { messages } = await client.icds.retrieve(entry.icd);
      const added = messages.find(({ key }) => key === entry.messages[0].message);
      expect(added?.payload).toEqual({
        format: "json",
        match: { type: "integer", pointer: "/id", value: "0" },
        fields: [],
      });
    });
  });

  it("should list the fields of an entry", async () => {
    const payload = icd.textPayloadZ.parse({
      format: "text",
      fields: [
        icd.delimitedTextFieldZ.parse({ name: "temperature", encoding: "delimited" }),
      ],
    });
    await renderEntries({ entries: [await createEntry(client, payload)] });
    await screen.findByRole("treeitem", { name: /^temperature/ });
  });

  it("should switch an entry off", async () => {
    const { key, device } = await renderEntries();
    const item = await addEntry(device);
    fireEvent.click(within(item).getByRole("checkbox", { name: "Enabled" }));
    await waitFor(async () =>
      expect((await retrieveEntries(key))[0].disabled).toBe(true),
    );
  });

  it("should mark a field whose channel deploying replaces as a new channel", async () => {
    const streamed = await client.channels.create({
      name: uniqueName("temperature"),
      dataType: DataType.FLOAT64,
      virtual: true,
    });
    const payload = icd.textPayloadZ.parse({
      format: "text",
      fields: [
        icd.delimitedTextFieldZ.parse({ name: "temperature", encoding: "delimited" }),
        icd.delimitedTextFieldZ.parse({ name: "pressure", encoding: "delimited" }),
      ],
    });
    const entry = await createEntry(client, payload);
    // The new channel of pressure stores the message on an index, which a virtual
    // channel cannot join.
    entry.messages[0].bindings[0].channel = streamed.key;
    await renderEntries({ entries: [entry] });
    await waitFor(() => expect(newMark("temperature")).not.toBeNull());
  });

  it("should keep the stored channel of a field that is turned off and on again", async () => {
    const device = uniqueName("port");
    const entry = await createEntry(client, TEMPERATURE);
    const stored: Task.StoredChannels["read"] = {};
    await ICD.configureEntries(client, [entry], { name: device }, stored);
    await renderEntries({ device, entries: [clearBindings(entry)], stored });
    // The mark shows until the plan finds the stored channel.
    await waitFor(() => expect(newMark("temperature")).toBeNull());
  });

  it("should offer no add in a preview", async () => {
    await renderEntries({ as: await createTestClientWithRole(client, "Viewer") });
    const details = await findDetailsPane();
    await within(details).findByText("No entry selected");
    expect(within(details).queryByRole("button", { name: "Add entry" })).toBeNull();
  });
});
