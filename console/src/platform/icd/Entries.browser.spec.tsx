// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  bus,
  icd,
  type project,
  serial,
  type Synnax,
  type task,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
} from "@synnaxlabs/client/testutil";
import { DataType, deep, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { ICD } from "@/platform/icd";
import {
  createEntry,
  expectRefused,
  pickMessage,
  pickNewMessage,
  typeText,
} from "@/platform/icd/testutil";
import { createInEachScope, expectScopedOptions } from "@/platform/project/testutil";
import { createScale, pickScale } from "@/platform/scale/testutil";
import { Task } from "@/platform/task";
import {
  awaitEditableForm,
  clickListButton,
  findDetailsPane,
  planChannelNames,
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
  /** The project of the task. Absent for a global one. */
  project?: project.Key;
}

/** Renders the entries of a new draft task. */
const renderEntries = async ({
  as,
  entries = [],
  device = uniqueName("port"),
  project,
}: RenderEntriesOptions = {}): Promise<Rendered> => {
  const Form = () => <ICD.Entries device={{ name: device }} />;
  const Renderer = Task.wrapForm<typeof schemas>({
    Form,
    schemas,
    deployConfigZ: schemas.config,
    type: "serial_read",
  });
  const draft = await client.tasks.create(
    {
      name: uniqueName("task"),
      type: "serial_read",
      config: schemas.config.parse({ entries }),
      project,
    },
    schemas,
  );
  await renderTaskFormTab(Renderer, { client, as, taskKey: draft.key, project });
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

const TEMPERATURE = icd.textPayloadZ.parse({
  format: "text",
  fields: [
    icd.delimitedTextFieldZ.parse({ name: "temperature", encoding: "delimited" }),
  ],
});

const BYTES_ERROR = "Bytes must be pairs of hex digits, such as 01 03";

const TEXT_ERROR = "Text must use escapes such as \\n or \\x1F";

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
    expect(entry.messages).toEqual([
      { message: messages[0].key, bindings: [], disabledBindings: [] },
    ]);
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
      replies: [],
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

  it("should offer the messages of the ICDs of its project and the global ones", async () => {
    const own = await client.projects.create({ name: uniqueName("project") });
    const entry = await createEntry(client, icd.payloadZ.parse({ format: "text" }));
    const prefix = await createInEachScope(
      client,
      own.key,
      async (name, project) =>
        await client.icds.create({
          name,
          messages: [
            {
              key: uuid.create(),
              name: "Message 1",
              payload: icd.payloadZ.parse({ format: "text" }),
              replies: [],
            },
          ],
          project,
        }),
    );
    await renderEntries({ entries: [entry], project: own.key });
    fireEvent.click(await findDialogTriggerByText("Message 1"));
    await expectScopedOptions(prefix, "Search message formats...");
  });

  it("should offer a field of a global ICD only the global enumerations", async () => {
    const own = await client.projects.create({ name: uniqueName("project") });
    const payload = icd.jsonPayloadZ.parse({
      format: "json",
      fields: [
        icd.jsonFieldZ.parse({ name: "state", pointer: "/state", type: "integer" }),
      ],
    });
    const entry = await createEntry(client, payload);
    const prefix = await createInEachScope(
      client,
      own.key,
      async (name, project) =>
        await client.enumerations.create({ name, entries: [], project }),
    );
    await renderEntries({ entries: [entry], project: own.key });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^state/ }));
    fireEvent.click(await screen.findByRole("button", { name: /^Enumeration/ }));
    fireEvent.change(await screen.findByPlaceholderText("Search enumerations..."), {
      target: { value: prefix },
    });
    await waitFor(() => {
      const offered = screen
        .getAllByRole("option")
        .flatMap(({ textContent }) => textContent.match(/_(own|other|global)/g) ?? []);
      expect(offered).toEqual(["_global"]);
    });
  });

  it("should make an entry read a new message of another format", async () => {
    const { key, device } = await renderEntries();
    const item = await addEntry(device);
    await pickNewMessage("Message 1", "Create text message");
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
    await dialog.findByRole("option", { name: "Create binary message" });
    expect(dialog.queryByRole("option", { name: "Create text message" })).toBeNull();
    expect(dialog.queryByRole("option", { name: "Create JSON message" })).toBeNull();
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
      name: "Create text message",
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

  it("should say that a virtual channel beside a saved field does not save its values", async () => {
    const names = ["temperature", "pressure"];
    const channels = await client.channels.create([
      { name: uniqueName("temperature"), dataType: DataType.FLOAT64, virtual: true },
      { name: uniqueName("pressure"), dataType: DataType.FLOAT64 },
    ]);
    const payload = icd.textPayloadZ.parse({
      format: "text",
      fields: names.map((name) =>
        icd.delimitedTextFieldZ.parse({ name, encoding: "delimited" }),
      ),
    });
    const entry = await createEntry(client, payload);
    entry.messages[0].bindings.forEach((b, i) => (b.channel = channels[i].key));
    await renderEntries({ entries: [entry] });
    const help = /its values are not saved/;
    fireEvent.click(await screen.findByRole("treeitem", { name: /^temperature/ }));
    await screen.findByText(help);
    fireEvent.click(await screen.findByRole("treeitem", { name: /^pressure/ }));
    await waitFor(() => expect(screen.queryByText(help)).toBeNull());
  });

  it("should say so when a message with a time reads only virtual channels", async () => {
    const { key: virtual } = await client.channels.create({
      name: uniqueName("temperature"),
      dataType: DataType.FLOAT64,
      virtual: true,
    });
    const time = icd.jsonFieldZ.parse({
      key: uuid.create(),
      name: "time",
      pointer: "/time",
      type: "timestamp",
      timeFormat: "unix_ms",
    });
    const temperature = icd.jsonFieldZ.parse({
      key: uuid.create(),
      name: "temperature",
      pointer: "/temperature",
      type: "float",
    });
    const payload = icd.jsonPayloadZ.parse({
      format: "json",
      fields: [time, temperature],
    });
    const entry = await createEntry(client, payload);
    entry.messages[0].time = time.key;
    entry.messages[0].bindings = [
      icd.readBindingZ.parse({ field: temperature.key, channel: virtual }),
    ];
    await renderEntries({ entries: [entry] });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^temperature/ }));
    await screen.findByText(/its values are not saved/);
  });

  it("should not say so when a message with no time reads only virtual channels", async () => {
    const { key: virtual, name } = await client.channels.create({
      name: uniqueName("temperature"),
      dataType: DataType.FLOAT64,
      virtual: true,
    });
    const entry = await createEntry(client, TEMPERATURE);
    entry.messages[0].bindings[0].channel = virtual;
    await renderEntries({ entries: [entry] });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^temperature/ }));
    await findDialogTriggerByText(name);
    expect(screen.queryByText(/its values are not saved/)).toBeNull();
  });

  it("should rename the channel of a field in its details", async () => {
    const held = await client.channels.create({
      name: uniqueName("held"),
      dataType: DataType.FLOAT64,
      virtual: true,
    });
    const entry = await createEntry(client, TEMPERATURE);
    entry.messages[0].bindings[0].channel = held.key;
    await renderEntries({ entries: [entry] });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^temperature/ }));
    const input = await screen.findByDisplayValue(held.name);
    const name = uniqueName("renamed");
    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: name } });
    fireEvent.blur(input);
    await waitFor(async () =>
      expect((await client.channels.retrieve(held.key)).name).toBe(name),
    );
  });

  it("should keep the channel of a field that is switched off and on again", async () => {
    const { key: held } = await client.channels.create({
      name: uniqueName("temperature"),
      dataType: DataType.FLOAT64,
    });
    const entry = await createEntry(client, TEMPERATURE);
    const [binding] = entry.messages[0].bindings;
    binding.channel = held;
    const { key } = await renderEntries({ entries: [entry] });
    const toggle = async () => {
      const item = await screen.findByRole("treeitem", { name: /^temperature/ });
      fireEvent.click(within(item).getByRole("checkbox"));
    };
    await toggle();
    await waitFor(async () =>
      expect((await retrieveEntries(key))[0].messages).toMatchObject([
        { bindings: [], disabledBindings: [binding] },
      ]),
    );
    await toggle();
    await waitFor(async () =>
      expect((await retrieveEntries(key))[0].messages).toMatchObject([
        { bindings: [binding], disabledBindings: [] },
      ]),
    );
  });

  it("should read a number field through a scale", async () => {
    const payload = icd.textPayloadZ.parse({
      format: "text",
      fields: [
        icd.delimitedTextFieldZ.parse({
          name: "pressure",
          encoding: "delimited",
          units: "bar",
        }),
      ],
    });
    const s = await createScale(client, { rawUnit: "bar" });
    const { key } = await renderEntries({
      entries: [await createEntry(client, payload)],
    });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^pressure/ }));
    await pickScale(s.name);
    await waitFor(async () => {
      const [entry] = await retrieveEntries(key);
      expect(entry.messages[0].bindings[0].scale).toBe(s.key);
    });
  });

  it("should warn that a scale takes another unit than the field", async () => {
    const payload = icd.textPayloadZ.parse({
      format: "text",
      fields: [
        icd.delimitedTextFieldZ.parse({
          name: "pressure",
          encoding: "delimited",
          units: "bar",
        }),
      ],
    });
    const s = await createScale(client, { rawUnit: "V" });
    const entry = await createEntry(client, payload);
    entry.messages[0].bindings[0].scale = s.key;
    await renderEntries({ entries: [entry] });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^pressure/ }));
    await screen.findByText(`${s.name} takes V, but this signal is in bar`);
  });

  it("should remove the scale and the raw readings of a field that turned to text", async () => {
    const payload = icd.jsonPayloadZ.parse({
      format: "json",
      fields: [
        icd.jsonFieldZ.parse({ name: "note", pointer: "/note", type: "string" }),
      ],
    });
    const s = await createScale(client, { rawUnit: "V" });
    const entry = await createEntry(client, payload);
    const [binding] = entry.messages[0].bindings;
    entry.messages[0].bindings = [{ ...binding, scale: s.key, raw: { channel: 0 } }];
    const { key } = await renderEntries({ entries: [entry] });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^note/ }));
    await screen.findByText(/no longer holds numbers/);
    fireEvent.click(screen.getByRole("button", { name: "Remove scale" }));
    await waitFor(async () =>
      expect((await retrieveEntries(key))[0].messages[0].bindings).toEqual([binding]),
    );
    expect(screen.queryByText(/no longer holds numbers/)).toBeNull();
  });

  it("should offer no scale for a text field", async () => {
    const payload = icd.jsonPayloadZ.parse({
      format: "json",
      fields: [
        icd.jsonFieldZ.parse({ name: "note", pointer: "/note", type: "string" }),
        icd.jsonFieldZ.parse({ name: "level", pointer: "/level", type: "float" }),
      ],
    });
    await renderEntries({ entries: [await createEntry(client, payload)] });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^level/ }));
    await screen.findByText("Scaling");
    fireEvent.click(await screen.findByRole("treeitem", { name: /^note/ }));
    await waitFor(() => expect(screen.queryByText("Scaling")).toBeNull());
  });

  it("should offer no add in a preview", async () => {
    await renderEntries({ as: await createTestClientWithRole(client, "Viewer") });
    const details = await findDetailsPane();
    await within(details).findByText("No entry selected");
    expect(within(details).queryByRole("button", { name: "Add entry" })).toBeNull();
  });

  /** Gives the form the planned channel name of the first field of each entry. */
  const planNames = (
    key: task.Key,
    entries: bus.ReadEntry[],
    names: string[],
  ): void => {
    const { config } = deep.path<Task.Values<typeof schemas>>();
    planChannelNames(
      client,
      entries.map((entry, i) => [
        config.entries[entry.key].messages[0].bindings[0].channel,
        names[i],
      ]),
      { key, config: { entries } },
    );
  };

  it("should show the planned channel name of each entry", async () => {
    const pressure = icd.textPayloadZ.parse({
      format: "text",
      fields: [
        icd.delimitedTextFieldZ.parse({ name: "pressure", encoding: "delimited" }),
      ],
    });
    const entries = [
      await createEntry(client, TEMPERATURE),
      await createEntry(client, pressure),
    ];
    const { key } = await renderEntries({ entries });
    planNames(key, entries, ["port_1_temperature", "port_2_pressure"]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /^temperature/ }));
    await screen.findByPlaceholderText("port_1_temperature");
    fireEvent.click(await screen.findByRole("treeitem", { name: /^pressure/ }));
    await screen.findByPlaceholderText("port_2_pressure");
  });

  it("should show the planned channel name of a time field that a message reads alone", async () => {
    const time = icd.jsonFieldZ.parse({
      key: uuid.create(),
      name: "time",
      pointer: "/time",
      type: "timestamp",
      timeFormat: "unix_ms",
    });
    const payload = icd.jsonPayloadZ.parse({ format: "json", fields: [time] });
    const entry = await createEntry(client, payload);
    entry.messages[0].time = time.key;
    const { key } = await renderEntries({ entries: [entry] });
    planNames(key, [entry], ["port_1_time"]);
    const { name } = await client.icds.retrieve(entry.icd);
    fireEvent.click(await screen.findByRole("treeitem", { name: new RegExp(name) }));
    await screen.findByPlaceholderText("port_1_time");
  });

  describe("requests", () => {
    /** Renders a task with one new entry of a binary message, selected. */
    const renderEntry = async (): Promise<task.Key> => {
      const { key, device } = await renderEntries();
      await addEntry(device);
      await awaitEntries(key, 1);
      return key;
    };

    /** Renders a task with one stored entry of payload, selected. */
    const renderStored = async (
      payload: icd.Payload,
      rest: Partial<bus.ReadEntry> = {},
    ): Promise<{ key: task.Key; entry: bus.ReadEntry }> => {
      const entry = await createEntry(client, payload, rest);
      const { key } = await renderEntries({ entries: [entry] });
      const { name } = await client.icds.retrieve(entry.icd);
      fireEvent.click(await screen.findByRole("treeitem", { name: new RegExp(name) }));
      return { key, entry };
    };

    const TEXT = icd.textPayloadZ.parse({ format: "text", fields: [] });

    /** @returns the message of the ICD of entry with name, once it holds one. */
    const awaitMessage = async (
      entry: bus.ReadEntry,
      name: string,
    ): Promise<icd.Message> =>
      await waitFor(async () => {
        const { messages } = await client.icds.retrieve(entry.icd);
        const found = messages.find((m) => m.name === name);
        if (found == null) throw new Error(`no message named ${name}`);
        return found;
      });

    it("should make a binary request from typed bytes, answered by the message the entry reads", async () => {
      const key = await renderEntry();
      const bytes = await typeText(/^Add request bytes/, "0x01 0302");
      const [entry] = await waitFor(async () => {
        const entries = await retrieveEntries(key);
        expect(entries[0].requests).toHaveLength(1);
        return entries;
      });
      const message = await awaitMessage(entry, "Request");
      expect(entry.requests[0]).toMatchObject({
        rate: 1,
        message: { message: message.key, bindings: [] },
      });
      expect(message.replies).toEqual([entry.messages[0].message]);
      expect(message.payload).toMatchObject({
        format: "binary",
        fields: [
          { name: "byte 1", kind: "unsigned", startBit: 0, bitLength: 8, default: "1" },
          { name: "byte 2", kind: "unsigned", startBit: 8, bitLength: 8, default: "3" },
          {
            name: "byte 3",
            kind: "unsigned",
            startBit: 16,
            bitLength: 8,
            default: "2",
          },
        ],
      });
      expect(
        await screen.findByLabelText<HTMLInputElement>(/^Request 1 bytes/),
      ).toHaveValue("01 03 02");
      expect(bytes.value).toBe("");
    });

    it("should keep bytes that do not parse, with their error, and add no request", async () => {
      const key = await renderEntry();
      const bytes = await screen.findByLabelText(/^Add request bytes/);
      const { width } = bytes.getBoundingClientRect();
      await expectRefused(
        await typeText(/^Add request bytes/, "01 0"),
        "01 0",
        BYTES_ERROR,
      );
      expect(bytes.getBoundingClientRect().width).toBe(width);
      expect((await retrieveEntries(key))[0].requests).toEqual([]);
    });

    it("should change the bytes of a request message in place", async () => {
      const key = await renderEntry();
      await typeText(/^Add request bytes/, "01");
      const [entry] = await waitFor(async () => {
        const entries = await retrieveEntries(key);
        expect(entries[0].requests).toHaveLength(1);
        return entries;
      });
      const made = await awaitMessage(entry, "Request");
      await typeText(/^Request 1 bytes/, "02 04");
      await waitFor(async () => {
        const changed = await awaitMessage(entry, "Request");
        expect(changed.key).toBe(made.key);
        expect(changed.payload.fields.map((f) => f.default)).toEqual(["2", "4"]);
        expect(changed.payload.fields[0].key).toBe(made.payload.fields[0].key);
      });
      expect((await retrieveEntries(key))[0].requests[0].message.message).toBe(
        made.key,
      );
    });

    it("should send one message for two requests of the same bytes", async () => {
      const key = await renderEntry();
      await typeText(/^Add request bytes/, "01");
      await screen.findByLabelText(/^Request 1 bytes/);
      await typeText(/^Add request bytes/, "01");
      const [entry] = await waitFor(async () => {
        const entries = await retrieveEntries(key);
        expect(entries[0].requests).toHaveLength(2);
        return entries;
      });
      const [first, second] = entry.requests;
      expect(second.message.message).toBe(first.message.message);
      const { messages } = await client.icds.retrieve(entry.icd);
      expect(messages.map(({ name }) => name)).toEqual(["Message 1", "Request"]);
    });

    it("should give a request its own message when its bytes change and another request sends the same message", async () => {
      const key = await renderEntry();
      await typeText(/^Add request bytes/, "01");
      await screen.findByLabelText(/^Request 1 bytes/);
      await typeText(/^Add request bytes/, "01");
      const [entry] = await waitFor(async () => {
        const entries = await retrieveEntries(key);
        expect(entries[0].requests).toHaveLength(2);
        return entries;
      });
      const shared = await awaitMessage(entry, "Request");
      await typeText(/^Request 1 bytes/, "02");
      const [first, second] = await waitFor(async () => {
        const { requests } = (await retrieveEntries(key))[0];
        expect(requests[0].message.message).not.toBe(shared.key);
        return requests;
      });
      expect(second.message.message).toBe(shared.key);
      const { messages } = await client.icds.retrieve(entry.icd);
      const own = messages.find((m) => m.key === first.message.message);
      expect(own?.payload.fields.map((f) => f.default)).toEqual(["2"]);
      expect(own?.replies).toEqual(shared.replies);
      const kept = messages.find((m) => m.key === shared.key);
      expect(kept?.payload.fields.map((f) => f.default)).toEqual(["1"]);
    });

    it("should change the bytes of a stored request's message in place when the form opens again", async () => {
      const level = icd.binaryFieldZ.parse({ name: "level", kind: "unsigned" });
      const read = icd.messageZ.parse({
        name: "Message 1",
        payload: icd.binaryPayloadZ.parse({ format: "binary", fields: [level] }),
      });
      const query = icd.messageZ.parse({
        name: "Query",
        payload: icd.binaryPayloadZ.parse({
          format: "binary",
          fields: [
            icd.binaryFieldZ.parse({ name: "byte 1", kind: "unsigned", default: "1" }),
          ],
        }),
        replies: [read.key],
      });
      const format = await client.icds.create({
        name: uniqueName("icd"),
        messages: [read, query],
      });
      const entry = bus.readEntryZ.parse({
        icd: format.key,
        messages: [{ message: read.key }],
        requests: [{ message: { message: query.key } }],
      });
      const { key } = await renderEntries({ entries: [entry] });
      fireEvent.click(
        await screen.findByRole("treeitem", { name: new RegExp(format.name) }),
      );
      await screen.findByLabelText(/^Request 1 bytes/);
      await typeText(/^Request 1 bytes/, "02");
      await waitFor(async () => {
        const { messages } = await client.icds.retrieve(format.key);
        expect(messages.map(({ key }) => key)).toEqual([read.key, query.key]);
        const changed = messages.find((m) => m.key === query.key);
        expect(changed?.payload.fields.map((f) => f.default)).toEqual(["2"]);
      });
      expect((await retrieveEntries(key))[0].requests[0].message.message).toBe(
        query.key,
      );
    });

    it("should remove a request, and the message that its bytes made, when the bytes are cleared", async () => {
      const key = await renderEntry();
      await typeText(/^Add request bytes/, "01");
      const [entry] = await waitFor(async () => {
        const entries = await retrieveEntries(key);
        expect(entries[0].requests).toHaveLength(1);
        return entries;
      });
      await awaitMessage(entry, "Request");
      await typeText(/^Request 1 bytes/, "");
      await waitFor(async () => {
        expect((await retrieveEntries(key))[0].requests).toEqual([]);
        const { messages } = await client.icds.retrieve(entry.icd);
        expect(messages.map(({ name }) => name)).toEqual(["Message 1"]);
      });
    });

    it("should keep a picked message in the ICD when its request is removed", async () => {
      const read = icd.messageZ.parse({ name: "Message 1", payload: TEXT });
      const query = icd.messageZ.parse({
        name: "Query",
        payload: icd.payloadZ.parse({ format: "text", prefix: "READ?\n" }),
      });
      const format = await client.icds.create({
        name: uniqueName("icd"),
        messages: [read, query],
      });
      const entry = bus.readEntryZ.parse({
        icd: format.key,
        messages: [{ message: read.key }],
      });
      const { key } = await renderEntries({ entries: [entry] });
      fireEvent.click(
        await screen.findByRole("treeitem", { name: new RegExp(format.name) }),
      );
      await pickMessage(/^Add request message/, "Query");
      await waitFor(async () =>
        expect((await retrieveEntries(key))[0].requests).toHaveLength(1),
      );
      fireEvent.click(screen.getByRole("button", { name: "Remove request 1" }));
      await waitFor(async () =>
        expect((await retrieveEntries(key))[0].requests).toEqual([]),
      );
      const { messages } = await client.icds.retrieve(entry.icd);
      expect(messages.map(({ name }) => name)).toEqual(["Message 1", "Query"]);
    });

    it("should give a value to each field that a picked message sends with no default", async () => {
      const level = icd.binaryFieldZ.parse({ name: "level", kind: "unsigned" });
      const payload = icd.binaryPayloadZ.parse({ format: "binary", fields: [level] });
      const { key } = await renderStored(payload);
      await pickMessage(/^Add request message/, "Message 1");
      const [entry] = await waitFor(async () => {
        const entries = await retrieveEntries(key);
        expect(entries[0].requests).toHaveLength(1);
        return entries;
      });
      expect(entry.requests[0].message.bindings).toEqual([
        { type: "value", field: level.key, value: expect.anything() },
      ]);
      expect(await screen.findByLabelText(/^level/)).toBeTruthy();
      expect(screen.queryByLabelText(/^Request 1 bytes/)).toBeNull();
    });

    it("should set the rate of a request", async () => {
      const key = await renderEntry();
      await typeText(/^Add request bytes/, "01");
      await typeText(/^Request 1 rate/, "4");
      await waitFor(async () =>
        expect((await retrieveEntries(key))[0].requests[0]?.rate).toBe(4),
      );
    });

    it("should show the error of a rate under it", async () => {
      await renderEntry();
      await typeText(/^Add request bytes/, "01");
      const bytes = await screen.findByLabelText(/^Request 1 bytes/);
      const { width } = bytes.getBoundingClientRect();
      const rate = await typeText(/^Request 1 rate/, "0");
      await expectRefused(rate, "0", RATE_ERROR);
      expect(bytes.getBoundingClientRect().width).toBe(width);
    });

    it("should make a text start request with escapes, which names no reply", async () => {
      const { key, entry } = await renderStored(TEXT);
      const start = await typeText(/^Start request bytes/, "SUB temps\\r\\n");
      const message = await awaitMessage(entry, "Start request");
      expect(message.payload).toMatchObject({
        format: "text",
        prefix: "SUB temps\r\n",
        fields: [],
      });
      expect(message.replies).toEqual([]);
      await waitFor(async () =>
        expect((await retrieveEntries(key))[0].startRequest).toEqual({
          message: message.key,
          bindings: [],
          disabledBindings: [],
        }),
      );
      expect(start.value).toBe("SUB temps\\r\\n");
    });

    it("should keep text with an unknown escape, with its error", async () => {
      const { key } = await renderStored(TEXT);
      await expectRefused(
        await typeText(/^Start request bytes/, "a\\q"),
        "a\\q",
        TEXT_ERROR,
      );
      expect((await retrieveEntries(key))[0].startRequest).toBeUndefined();
    });

    it("should make a JSON request with a field for each value of a typed document", async () => {
      const json = icd.jsonPayloadZ.parse({ format: "json" });
      const { key, entry } = await renderStored(json);
      await typeText(/^Add request bytes/, '{"op":"read","args":{"n":2,"fast":true}}');
      const message = await awaitMessage(entry, "Request");
      expect(message.payload).toMatchObject({
        format: "json",
        fields: [
          { pointer: "/op", type: "string", default: "read" },
          { pointer: "/args/n", type: "integer", default: "2" },
          { pointer: "/args/fast", type: "boolean", default: true },
        ],
      });
      await waitFor(async () =>
        expect((await retrieveEntries(key))[0].requests).toHaveLength(1),
      );
      expect(
        await screen.findByLabelText<HTMLInputElement>(/^Request 1 bytes/),
      ).toHaveValue('{"op":"read","args":{"n":2,"fast":true}}');
    });

    it("should show the requests of a stored entry", async () => {
      const read = icd.messageZ.parse({ name: "Reading", payload: TEXT });
      const query = icd.messageZ.parse({
        name: "Query",
        payload: icd.payloadZ.parse({ format: "text", prefix: "READ?\r\n" }),
        replies: [read.key],
      });
      const hello = icd.messageZ.parse({
        name: "Hello",
        payload: icd.payloadZ.parse({ format: "text", prefix: "HI\n" }),
      });
      const format = await client.icds.create({
        name: uniqueName("icd"),
        messages: [read, query, hello],
      });
      const entry = bus.readEntryZ.parse({
        icd: format.key,
        messages: [{ message: read.key }],
        startRequest: { message: hello.key },
        requests: [{ message: { message: query.key }, rate: 4 }],
      });
      await renderEntries({ entries: [entry] });
      fireEvent.click(
        await screen.findByRole("treeitem", { name: new RegExp(format.name) }),
      );
      expect(
        await screen.findByLabelText<HTMLInputElement>(/^Request 1 bytes/),
      ).toHaveValue("READ?\\r\\n");
      expect(screen.getByLabelText<HTMLInputElement>(/^Request 1 rate/)).toHaveValue(
        "4",
      );
      expect(
        screen.getByLabelText<HTMLInputElement>(/^Start request bytes/),
      ).toHaveValue("HI\\n");
      expect(screen.getByRole("button", { name: /^Replies/ })).toHaveTextContent(
        "Reading",
      );
    });

    it("should end each request row with its rate, so the rates line up", async () => {
      const read = icd.messageZ.parse({ name: "Reading", payload: TEXT });
      const query = icd.messageZ.parse({
        name: "Query",
        payload: icd.payloadZ.parse({ format: "text", prefix: "READ?\r\n" }),
      });
      // A message with a field holds more than fixed bytes, so its row has no bytes.
      const level = icd.textFieldZ.parse({
        name: "level",
        encoding: "delimited",
        position: 1,
        default: 1,
      });
      const set = icd.messageZ.parse({
        name: "Set",
        payload: icd.payloadZ.parse({ format: "text", prefix: "SET", fields: [level] }),
      });
      const format = await client.icds.create({
        name: uniqueName("icd"),
        messages: [read, query, set],
      });
      const entry = bus.readEntryZ.parse({
        icd: format.key,
        messages: [{ message: read.key }],
        requests: [
          { message: { message: query.key }, rate: 4 },
          { message: { message: set.key }, rate: 2 },
        ],
      });
      await renderEntries({ entries: [entry] });
      fireEvent.click(
        await screen.findByRole("treeitem", { name: new RegExp(format.name) }),
      );
      const typed = await screen.findByLabelText(/^Request 1 rate/);
      const picked = screen.getByLabelText(/^Request 2 rate/);
      expect(screen.getByLabelText(/^Request 1 bytes/)).toBeTruthy();
      expect(screen.queryByLabelText(/^Request 2 bytes/)).toBeNull();
      const [a, b] = [typed, picked].map((el) => el.getBoundingClientRect());
      expect(b.right).toBeCloseTo(a.right);
      expect(b.width).toBeCloseTo(a.width);
    });
  });
});
