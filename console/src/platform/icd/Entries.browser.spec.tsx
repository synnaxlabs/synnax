// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bus, icd, serial, type Synnax, type task } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
} from "@synnaxlabs/client/testutil";
import { DataType, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { ICD } from "@/platform/icd";
import {
  createEntry,
  createModeEntry,
  createModeField,
  expectRefused,
  pickNewMessage,
  setField,
  typeText,
} from "@/platform/icd/testutil";
import { Task } from "@/platform/task";
import {
  awaitEditableForm,
  clickListButton,
  findDetailsPane,
  renderTaskFormTab,
} from "@/platform/task/testutil";
import { findDialogTriggerByText } from "@/testutil";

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
  entries?: bus.ReadEntry[];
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
  const Form = () => <ICD.Entries device={{ name: device, read: stored }} />;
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

const retrieveEntries = async (key: task.Key): Promise<bus.ReadEntry[]> =>
  (await client.tasks.retrieve({ key, schemas })).config.entries;

/** @returns the entries of the task, once it holds count of them. */
const awaitEntries = async (key: task.Key, count: number): Promise<bus.ReadEntry[]> =>
  await waitFor(async () => {
    const entries = await retrieveEntries(key);
    expect(entries).toHaveLength(count);
    return entries;
  });

/** Adds an entry, and waits for the tree to show it under the name of its ICD. */
const addEntry = async (icdName: string): Promise<HTMLElement> => {
  const count = screen.queryAllByRole("treeitem", { name: new RegExp(icdName) }).length;
  await clickListButton("Add entry");
  return await waitFor(() => {
    const items = screen.getAllByRole("treeitem", { name: new RegExp(icdName) });
    expect(items).toHaveLength(count + 1);
    return items[count];
  });
};

/**
 * Adds a message from the context menu of an entry that reads no message of the ICD
 * it shares with an entry that reads payload, and checks the added payload.
 */
const addMessageToUnreadEntry = async (
  payload: icd.Payload,
  expectAdded: (added: icd.Payload | undefined) => void,
): Promise<void> => {
  const reading = await createEntry(client, payload);
  const gone = bus.readEntryZ.parse({ icd: reading.icd, messages: [] });
  const { key } = await renderEntries({ entries: [reading, gone] });
  const { name } = await client.icds.retrieve(reading.icd);
  const items = await screen.findAllByRole("treeitem", { name: new RegExp(name) });
  fireEvent.contextMenu(items[items.length - 1]);
  fireEvent.click(await screen.findByRole("menuitem", { name: "Add message" }));
  await waitFor(async () => {
    const [, entry] = await retrieveEntries(key);
    expect(entry.messages).toHaveLength(1);
    const { messages } = await client.icds.retrieve(entry.icd);
    expectAdded(messages.find(({ key }) => key === entry.messages[0].message)?.payload);
  });
};

/** @returns the new channel mark of the tree item of the field with name, or null. */
const newMark = (name: string): HTMLElement | null =>
  within(screen.getByRole("treeitem", { name: new RegExp(`^${name}`) })).queryByRole(
    "img",
    { name: "New channel" },
  );

/** @returns entry with no channel bound, as after its fields are turned off and on. */
const clearBindings = (entry: bus.ReadEntry): bus.ReadEntry => ({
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

const QUERY_ERROR = "Query must be pairs of hex digits, such as 01 03";

const START_HEX_ERROR = "Start request must be pairs of hex digits, such as 01 03";

const START_TEXT_ERROR =
  "Start request must be text, with escapes such as \\n or \\x1F";

const RATE_ERROR = "Rate must be greater than 0";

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

  it("should keep the panes and focus the tree on the new entry after an add that makes an ICD", async () => {
    const { device } = await renderEntries();
    const pane = await findDetailsPane();
    const item = await addEntry(device);
    expect(await findDetailsPane()).toBe(pane);
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("tree")));
    expect(item.getAttribute("aria-selected")).toBe("true");
  });

  it("should keep the panes after a remove that closes an ICD", async () => {
    const binary = icd.binaryPayloadZ.parse({ format: "binary" });
    const first = await createEntry(client, binary);
    const second = await createEntry(client, binary);
    await renderEntries({ entries: [first, second] });
    const pane = await findDetailsPane();
    const { name } = await client.icds.retrieve(second.icd);
    const [item] = await screen.findAllByRole("treeitem", { name: new RegExp(name) });
    fireEvent.contextMenu(item);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Remove" }));
    await waitFor(() =>
      expect(
        screen.queryAllByRole("treeitem", { name: new RegExp(name) }),
      ).toHaveLength(0),
    );
    expect(await findDetailsPane()).toBe(pane);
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

  it("should add a message to an entry from its details, and focus the tree on it", async () => {
    const { key, device } = await renderEntries();
    await addEntry(device);
    // A click focuses the button, so the tree must take focus back.
    const add = await screen.findByRole("button", { name: "Add message" });
    act(() => add.focus());
    fireEvent.click(add);
    await waitFor(async () => {
      const [entry] = await retrieveEntries(key);
      const { messages } = await client.icds.retrieve(entry.icd);
      expect(messages.map(({ name, payload }) => [name, payload.format])).toEqual([
        ["Message 1", "binary"],
        ["Message 2", "binary"],
      ]);
      expect(entry.messages.map(({ message }) => message)).toEqual(
        messages.map(({ key }) => key),
      );
    });
    const item = screen.getByRole("treeitem", { name: /Message 2/ });
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("tree")));
    expect(item.getAttribute("aria-selected")).toBe("true");
  });

  it("should add a message with the default delimiter beside a text message whose delimiter is cleared", async () => {
    const entry = await createEntry(client, { ...TEMPERATURE, delimiter: ";" });
    await renderEntries({ entries: [entry] });
    const { name } = await client.icds.retrieve(entry.icd);
    fireEvent.click(await screen.findByRole("treeitem", { name: new RegExp(name) }));
    const details = await findDetailsPane();
    fireEvent.change(await within(details).findByLabelText(/^Delimiter/), {
      target: { value: "" },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Add message" }));
    await waitFor(async () =>
      expect(
        (await client.icds.retrieve(entry.icd)).messages.map(({ payload }) => payload),
      ).toMatchObject([{ format: "text" }, { format: "text", delimiter: "," }]),
    );
  });

  it("should add a field to the message of an entry from its details, and focus the tree on it", async () => {
    const json = icd.jsonPayloadZ.parse({ format: "json" });
    const entry = await createEntry(client, json);
    const { key } = await renderEntries({ entries: [entry] });
    const { name } = await client.icds.retrieve(entry.icd);
    fireEvent.click(await screen.findByRole("treeitem", { name: new RegExp(name) }));
    const details = await findDetailsPane();
    fireEvent.click(await within(details).findByRole("button", { name: "Add field" }));
    await waitFor(async () => {
      const [saved] = await retrieveEntries(key);
      const { messages } = await client.icds.retrieve(saved.icd);
      expect(messages[0].payload.fields).toHaveLength(1);
      expect(saved.messages[0].bindings.map(({ field }) => field)).toEqual([
        messages[0].payload.fields[0].key,
      ]);
    });
    const item = screen.getByRole("treeitem", { selected: true });
    expect(item).toBe(screen.getByRole("treeitem", { name: /^Field 1/ }));
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("tree")));
  });

  it("should show and edit a message of an entry that reads several", async () => {
    const message = (name: string, value: string): icd.Message => ({
      key: uuid.create(),
      name,
      payload: icd.jsonPayloadZ.parse({
        format: "json",
        match: { type: "string", pointer: "/kind", value },
      }),
    });
    const reads = [message("Reading", "reading"), message("Alarm", "alarm")];
    const format = await client.icds.create({
      name: uniqueName("icd"),
      messages: reads,
    });
    const { key } = await renderEntries({
      entries: [
        bus.readEntryZ.parse({
          icd: format.key,
          messages: reads.map((m) => icd.readMessageZ.parse({ message: m.key })),
        }),
      ],
    });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^Alarm/ }));
    const details = await findDetailsPane();
    await within(details).findByDisplayValue("Alarm");
    await within(details).findByText("Values");
    await within(details).findByDisplayValue("alarm");
    await within(details).findByText("Arrival time");
    fireEvent.click(within(details).getByRole("button", { name: "Add field" }));
    await waitFor(async () => {
      const [saved] = await retrieveEntries(key);
      const { messages } = await client.icds.retrieve(format.key);
      const alarm = messages.find(({ name }) => name === "Alarm");
      expect(alarm?.payload.fields).toHaveLength(1);
      expect(saved.messages.map(({ bindings }) => bindings.length)).toEqual([0, 1]);
    });
  });

  it("should make an entry read a new message of another format", async () => {
    const { key, device } = await renderEntries();
    const item = await addEntry(device);
    await pickNewMessage("Message 1", "New text message");
    await within(item).findByText("TEXT");
    await waitFor(async () => {
      const [entry] = await retrieveEntries(key);
      // The form made the binary message and it has no fields, so it leaves the ICD.
      const { messages } = await client.icds.retrieve(entry.icd);
      expect(messages.map(({ payload }) => payload.format)).toEqual(["text"]);
      expect(entry.messages).toMatchObject([{ message: messages[0].key }]);
    });
  });

  it("should add an entry that reads a message of the format the other entries read", async () => {
    const text = icd.textPayloadZ.parse({ format: "text" });
    const { key } = await renderEntries({ entries: [await createEntry(client, text)] });
    await clickListButton("Add entry");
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
    await clickListButton("Add entry");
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
    await clickListButton("Add entry");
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
    await addMessageToUnreadEntry(
      icd.binaryPayloadZ.parse({ format: "binary" }),
      (added) => expect(added?.format).toBe("binary"),
    );
  });

  it("should offer an entry only the format of the other enabled entries", async () => {
    const binary = icd.binaryPayloadZ.parse({ format: "binary" });
    await renderEntries({
      entries: [await createEntry(client, binary), await createEntry(client, binary)],
    });
    fireEvent.click((await screen.findAllByRole("treeitem", { name: /BINARY/ }))[0]);
    fireEvent.click(await findDialogTriggerByText("Message 1"));
    const dialogs = await screen.findAllByRole("dialog");
    const dialog = within(dialogs[dialogs.length - 1]);
    await dialog.findByRole("option", { name: "New binary message" });
    expect(dialog.queryByRole("option", { name: "New text message" })).toBeNull();
    expect(dialog.queryByRole("option", { name: "New JSON message" })).toBeNull();
  });

  it("should offer every format to an entry when the other entries are off", async () => {
    const binary = icd.binaryPayloadZ.parse({ format: "binary" });
    await renderEntries({
      entries: [
        await createEntry(client, binary),
        await createEntry(client, binary, { disabled: true }),
      ],
    });
    fireEvent.click((await screen.findAllByRole("treeitem", { name: /BINARY/ }))[0]);
    fireEvent.click(await findDialogTriggerByText("Message 1"));
    const dialogs = await screen.findAllByRole("dialog");
    await within(dialogs[dialogs.length - 1]).findByRole("option", {
      name: "New text message",
    });
  });

  it("should add a message with the match rule of the other entries to an entry that reads no message its ICD holds", async () => {
    await addMessageToUnreadEntry(
      icd.jsonPayloadZ.parse({
        format: "json",
        match: { type: "integer", pointer: "/id", value: "3" },
      }),
      (added) =>
        expect(added).toEqual({
          format: "json",
          match: { type: "integer", pointer: "/id", value: "0" },
          fields: [],
        }),
    );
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

  it("should preview a channel name with the device and the position of each entry", async () => {
    const pressure = icd.textPayloadZ.parse({
      format: "text",
      fields: [
        icd.delimitedTextFieldZ.parse({ name: "pressure", encoding: "delimited" }),
      ],
    });
    const { device } = await renderEntries({
      entries: [
        await createEntry(client, TEMPERATURE),
        await createEntry(client, pressure),
      ],
    });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^temperature/ }));
    await screen.findByDisplayValue(`${device}_1_temperature`);
    fireEvent.click(await screen.findByRole("treeitem", { name: /^pressure/ }));
    await screen.findByDisplayValue(`${device}_2_pressure`);
  });

  it("should preview a numbered name for the new channel of a field whose name is taken", async () => {
    const device = uniqueName("port");
    await client.channels.create({
      name: `${device}_1_temperature`,
      dataType: DataType.FLOAT64,
      virtual: true,
    });
    await renderEntries({ device, entries: [await createEntry(client, TEMPERATURE)] });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^temperature/ }));
    await screen.findByDisplayValue(`${device}_1_temperature_2`);
  });

  it("should preview the names that deploying gives the channels of multiplexed fields", async () => {
    const device = uniqueName("port");
    const entry = await createModeEntry(
      client,
      createModeField("speed", 1, [1]),
      createModeField("torque", 1, [2]),
    );
    const names = [`${device}_1_speed`, `${device}_1_torque`];
    for (const name of names)
      await client.channels.create({ name, dataType: DataType.UINT64, virtual: true });
    await renderEntries({ device, entries: [entry] });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^speed/ }));
    await screen.findByDisplayValue(`${names[0]}_2`);
    fireEvent.click(await screen.findByRole("treeitem", { name: /^torque/ }));
    await screen.findByDisplayValue(`${names[1]}_2`);
    await ICD.configureEntries(client, [entry], { name: device }, {});
    const { bindings } = entry.messages[0];
    const channels = await client.channels.retrieve(bindings.map((b) => b.channel));
    expect(channels.map(({ name }) => name).toSorted()).toEqual(
      names.map((name) => `${name}_2`),
    );
  });

  it("should keep the channel of a field that moves to another multiplexor value", async () => {
    const device = uniqueName("port");
    const gear = createModeField("gear", 2, [1]);
    const entry = await createModeEntry(
      client,
      gear,
      createModeField("speed", 1, [1]),
      createModeField("torque", 1, [2]),
    );
    const stored: Task.StoredChannels["read"] = {};
    await ICD.configureEntries(client, [entry], { name: device }, stored);
    const { message } = entry.messages[0];
    await renderEntries({ device, entries: [entry], stored });
    const moved = { ...gear, name: "gearbox", multiplexValues: [2] };
    await setField(client, { icd: entry.icd, message }, moved);
    await screen.findByRole("treeitem", { name: /^gearbox/ });
    expect(newMark("gearbox")).toBeNull();
    expect(newMark("speed")).toBeNull();
    expect(newMark("torque")).toBeNull();
  });

  it("should preview the stored channel of a field that is turned off and on again", async () => {
    const device = uniqueName("port");
    const entry = await createEntry(client, TEMPERATURE);
    const stored: Task.StoredChannels["read"] = {};
    await ICD.configureEntries(client, [entry], { name: device }, stored);
    // A name the planner cannot derive, so only the stored channels find it.
    const renamed = uniqueName("renamed");
    await client.channels.rename(entry.messages[0].bindings[0].channel, renamed);
    await renderEntries({ device, entries: [clearBindings(entry)], stored });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^temperature/ }));
    await screen.findByDisplayValue(renamed);
  });

  it("should preview the stored channel of each multiplexed field that is turned off and on again", async () => {
    const device = uniqueName("port");
    const entry = await createModeEntry(
      client,
      createModeField("speed", 1, [1]),
      createModeField("torque", 1, [2]),
    );
    const stored: Task.StoredChannels["read"] = {};
    await ICD.configureEntries(client, [entry], { name: device }, stored);
    // Names the planner cannot derive, so only the stored channels find them.
    const renamed = [uniqueName("speed"), uniqueName("torque")];
    for (const [i, { channel }] of entry.messages[0].bindings.entries())
      await client.channels.rename(channel, renamed[i]);
    await renderEntries({ device, entries: [clearBindings(entry)], stored });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^speed/ }));
    await screen.findByDisplayValue(renamed[0]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /^torque/ }));
    await screen.findByDisplayValue(renamed[1]);
  });

  it("should preview the stored channel of a time field that is turned off and on again", async () => {
    const device = uniqueName("port");
    const time = icd.jsonFieldZ.parse({
      key: uuid.create(),
      name: "time",
      pointer: "/time",
      type: "timestamp",
      timeFormat: "unix_ms",
    });
    const value = icd.jsonFieldZ.parse({
      key: uuid.create(),
      name: "value",
      pointer: "/value",
      type: "float",
    });
    const payload = icd.jsonPayloadZ.parse({ format: "json", fields: [time, value] });
    const entry = await createEntry(client, payload);
    entry.messages[0].time = time.key;
    const stored: Task.StoredChannels["read"] = {};
    await ICD.configureEntries(client, [entry], { name: device }, stored);
    const bound = entry.messages[0].bindings.find(({ field }) => field === time.key);
    // A name the planner cannot derive, so only the stored channels find it.
    const renamed = uniqueName("renamed");
    await client.channels.rename(bound?.channel ?? 0, renamed);
    await renderEntries({ device, entries: [clearBindings(entry)], stored });
    const { name } = await client.icds.retrieve(entry.icd);
    fireEvent.click(await screen.findByRole("treeitem", { name: new RegExp(name) }));
    await screen.findByDisplayValue(renamed);
  });

  describe("poll", () => {
    /** Renders a task with one entry, selected. */
    const renderEntry = async (): Promise<task.Key> => {
      const { key, device } = await renderEntries();
      await addEntry(device);
      await awaitEntries(key, 1);
      return key;
    };

    const retrievePoll = async (key: task.Key): Promise<bus.Poll | undefined> =>
      (await retrieveEntries(key))[0].poll;

    it("should poll with a query written in hexadecimal, at the default rate", async () => {
      const key = await renderEntry();
      expect(screen.queryByLabelText(/^Rate/)).toBeNull();
      const query = await typeText(/^Query/, "0x01 0302");
      await waitFor(async () =>
        expect(await retrievePoll(key)).toEqual({
          query: new Uint8Array([0x01, 0x03, 0x02]),
          rate: 1,
        }),
      );
      expect(query.value).toBe("01 03 02");
    });

    it("should keep the rate of a poll whose query changes", async () => {
      const key = await renderEntry();
      await typeText(/^Query/, "01");
      await typeText(/^Rate/, "4");
      await waitFor(async () => expect((await retrievePoll(key))?.rate).toBe(4));
      await typeText(/^Query/, "02");
      await waitFor(async () =>
        expect(await retrievePoll(key)).toEqual({
          query: new Uint8Array([0x02]),
          rate: 4,
        }),
      );
    });

    it("should save a new query while the rate is invalid, and keep the rate error", async () => {
      const key = await renderEntry();
      await typeText(/^Query/, "01");
      await waitFor(async () => expect(await retrievePoll(key)).toBeDefined());
      const rate = await typeText(/^Rate/, "0");
      await waitFor(() => expect(rate.getAttribute("aria-invalid")).toBe("true"));
      await typeText(/^Query/, "02");
      await waitFor(async () =>
        expect(await retrievePoll(key)).toEqual({
          query: new Uint8Array([0x02]),
          rate: 1,
        }),
      );
      expect(rate.getAttribute("aria-invalid")).toBe("true");
    });

    it("should show the error of a rate beside the query only on hover", async () => {
      const key = await renderEntry();
      await typeText(/^Query/, "01");
      await waitFor(async () => expect(await retrievePoll(key)).toBeDefined());
      const rate = await typeText(/^Rate/, "0");
      await waitFor(() => expect(rate.getAttribute("aria-invalid")).toBe("true"));
      expect(screen.queryByText(RATE_ERROR)).toBeNull();
      await expectRefused(rate, "0", RATE_ERROR);
    });

    it("should keep query text that does not parse, with its error", async () => {
      const key = await renderEntry();
      await expectRefused(await typeText(/^Query/, "01 0"), "01 0", QUERY_ERROR);
      expect(await retrievePoll(key)).toBeUndefined();
    });

    it("should show the query and rate of a stored poll", async () => {
      const payload = icd.textPayloadZ.parse({ format: "text", fields: [] });
      const entry = await createEntry(client, payload, {
        poll: { query: new Uint8Array([0x01, 0x03]), rate: 4 },
      });
      await renderEntries({ entries: [entry] });
      const { name } = await client.icds.retrieve(entry.icd);
      fireEvent.click(await screen.findByRole("treeitem", { name: new RegExp(name) }));
      expect(await screen.findByLabelText<HTMLInputElement>(/^Query/)).toHaveValue(
        "01 03",
      );
      expect(screen.getByLabelText<HTMLInputElement>(/^Rate/)).toHaveValue("4");
    });

    it("should stop polling when the query is cleared", async () => {
      const key = await renderEntry();
      await typeText(/^Query/, "01");
      await waitFor(async () => expect(await retrievePoll(key)).toBeDefined());
      await typeText(/^Query/, "");
      await waitFor(async () => expect(await retrievePoll(key)).toBeUndefined());
      expect(screen.queryByLabelText(/^Rate/)).toBeNull();
    });
  });

  describe("start request", () => {
    const retrieveStart = async (key: task.Key): Promise<Uint8Array> =>
      (await retrieveEntries(key))[0].startRequest;

    /** Renders a task with one stored entry of a new text message, selected. */
    const renderTextEntry = async (
      rest: Partial<bus.ReadEntry> = {},
    ): Promise<task.Key> => {
      const payload = icd.textPayloadZ.parse({ format: "text", fields: [] });
      const entry = await createEntry(client, payload, rest);
      const { key } = await renderEntries({ entries: [entry] });
      const { name } = await client.icds.retrieve(entry.icd);
      fireEvent.click(await screen.findByRole("treeitem", { name: new RegExp(name) }));
      return key;
    };

    it("should save a start request written in hexadecimal for an entry of binary messages", async () => {
      const { key, device } = await renderEntries();
      await addEntry(device);
      await awaitEntries(key, 1);
      const start = await typeText(/^Start request/, "0x01 0302");
      await waitFor(async () =>
        expect(await retrieveStart(key)).toEqual(new Uint8Array([0x01, 0x03, 0x02])),
      );
      expect(start.value).toBe("01 03 02");
    });

    it("should keep hexadecimal text that does not parse, with its error", async () => {
      const { key, device } = await renderEntries();
      await addEntry(device);
      await awaitEntries(key, 1);
      await expectRefused(
        await typeText(/^Start request/, "01 0"),
        "01 0",
        START_HEX_ERROR,
      );
      expect(await retrieveStart(key)).toEqual(new Uint8Array());
    });

    it("should save a start request written as text with escapes for an entry of text messages", async () => {
      const key = await renderTextEntry();
      const start = await typeText(/^Start request/, "SUB temps\\r\\n");
      await waitFor(async () =>
        expect(await retrieveStart(key)).toEqual(
          new TextEncoder().encode("SUB temps\r\n"),
        ),
      );
      expect(start.value).toBe("SUB temps\\r\\n");
    });

    it("should keep text with an unknown escape, with its error", async () => {
      const key = await renderTextEntry();
      await expectRefused(
        await typeText(/^Start request/, "a\\q"),
        "a\\q",
        START_TEXT_ERROR,
      );
      expect(await retrieveStart(key)).toEqual(new Uint8Array());
    });

    it("should show a stored start request as text for an entry of text messages", async () => {
      await renderTextEntry({
        startRequest: new TextEncoder().encode('{"op":"sub"}\n'),
      });
      expect(
        await screen.findByLabelText<HTMLInputElement>(/^Start request/),
      ).toHaveValue('{"op":"sub"}\\n');
    });

    it("should leave the entry with no start request when the text is cleared", async () => {
      const key = await renderTextEntry({
        startRequest: new TextEncoder().encode("go"),
      });
      await typeText(/^Start request/, "");
      await waitFor(async () =>
        expect(await retrieveStart(key)).toEqual(new Uint8Array()),
      );
    });
  });
});
