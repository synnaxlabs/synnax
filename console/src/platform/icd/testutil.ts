// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type access, bus, icd, type resource, type Synnax } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { type payload, uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, onTestFinished, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { findDialogTriggerByText } from "@/testutil";

/**
 * @returns an ICD key that the Core lists before random keys. The Core compares keys
 * from the last byte to the first, and these keys differ only in their first bytes.
 * Give an ICD at this key no messages: other specs expect none ahead of theirs.
 */
export const createFirstKey = (): icd.Key =>
  `${uuid.create().slice(0, 19)}8000-000000000000`;

/** @returns an ICD key that the Core lists after each key that ends in six 0 bytes. */
export const createSecondKey = (): icd.Key =>
  `${uuid.create().slice(0, 19)}8000-000000000001`;

/**
 * Opens the message format field that shows current, searches for term, such as the
 * name of an ICD or of a message, and waits for the search to answer: every option
 * shows term. Until then the list shows its first page, and the answer replaces those
 * rows, so a row found there can be detached by the next read.
 * @param listed - What the field lists, as its search field names them.
 * @returns the dialog.
 */
export const searchMessageFormats = async (
  current: string,
  term: string,
  listed: string = "message formats",
) => {
  fireEvent.click(await findDialogTriggerByText(current));
  const dialogs = await screen.findAllByRole("dialog");
  const dialog = within(dialogs[dialogs.length - 1]);
  fireEvent.change(await dialog.findByPlaceholderText(`Search ${listed}...`), {
    target: { value: term },
  });
  await waitFor(() => {
    const options = within(dialog.getByRole("listbox")).queryAllByRole("option");
    if (
      options.length === 0 ||
      options.some((o) => o.textContent?.includes(term) !== true)
    )
      throw new Error(`the search for ${term} has not answered`);
  });
  return dialog;
};

/**
 * Picks the message next of the ICD named icdName in the field that shows current.
 * listed is as in searchMessageFormats.
 */
export const pickMessageFormat = async (
  current: string,
  next: string,
  icdName: string,
  listed?: string,
): Promise<void> => {
  const dialog = await searchMessageFormats(current, icdName, listed);
  const option = await waitFor(() => {
    const options = within(dialog.getByRole("listbox")).queryAllByRole("option");
    const match = options.find((o) => within(o).queryByText(next) != null);
    if (match == null) throw new Error(`no ${next} of ${icdName}`);
    return match;
  });
  fireEvent.click(option);
};

/**
 * Opens the message format field that shows current, and clicks its create item named
 * text, such as "New text message".
 */
export const pickNewMessage = async (current: string, text: string): Promise<void> => {
  fireEvent.click(await findDialogTriggerByText(current));
  const dialogs = await screen.findAllByRole("dialog");
  const dialog = within(dialogs[dialogs.length - 1]);
  fireEvent.click(await dialog.findByRole("option", { name: text }));
};

/**
 * Picks option, such as "New message", in the select of the held message that the
 * fields of a shape read or send.
 * @param name - The name of the select. It ends with the message that the select shows,
 * so match its start, such as `/^Message of plant\/oven /`.
 */
export const pickMessage = async (name: string | RegExp, option: string) => {
  fireEvent.click(await screen.findByRole("button", { name }));
  fireEvent.click(await screen.findByRole("option", { name: option }));
};

/** Types text in the cycle field labeled label, then leaves the field. */
export const typeCycle = async (label: string, text: string): Promise<void> => {
  const input = await screen.findByLabelText(label);
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value: text } });
  fireEvent.blur(input);
};

/** A message of an ICD. */
interface MessageRef {
  icd: icd.Key;
  message: icd.MessageKey;
}

const fieldsPath = (message: icd.MessageKey): string[] => [
  "messages",
  message,
  "payload",
  "fields",
];

/**
 * Gives a field a new kind, in the ICD, and drops each option that the kind does not
 * have. after names the field it then follows.
 */
export const retype = async (
  client: Synnax,
  { icd: key, message }: MessageRef,
  field: icd.JSONField,
  kind: payload.Kind,
  after?: icd.FieldKey,
): Promise<void> => {
  const path = fieldsPath(message);
  const value = icd.jsonFieldZ.parse({ ...field, type: kind });
  await client.icds.dispatch(key, [
    icd.remove({ path, key: field.key }),
    icd.insert({ path, value, after }),
  ]);
};

/** Replaces the field of a message that has the key of field, in the ICD. */
export const setField = async (
  client: Synnax,
  { icd: key, message }: MessageRef,
  field: icd.JSONField | icd.BinaryField,
): Promise<void> => {
  await client.icds.dispatch(
    key,
    icd.set({ path: [...fieldsPath(message), field.key], value: field }),
  );
};

/** Removes a field of a message, in the ICD. */
export const removeField = async (
  client: Synnax,
  { icd: key, message }: MessageRef,
  field: icd.JSONField | icd.BinaryField,
): Promise<void> => {
  await client.icds.dispatch(
    key,
    icd.remove({ path: fieldsPath(message), key: field.key }),
  );
};

/** @returns the messages that the editor of the ICD selects in the store. */
export const selectedIn = (
  store: { getState: () => Session.State },
  key: icd.Key,
): icd.MessageKey[] | undefined =>
  documentIn(store.getState()[Session.ICD.SLICE_NAME], key)?.selected;

/** @returns the field that the editor of the ICD focuses next, in the store. */
export const focusedIn = (
  store: { getState: () => Session.State },
  key: icd.Key,
): icd.FieldKey | undefined =>
  documentIn(store.getState()[Session.ICD.SLICE_NAME], key)?.focused;

/** @returns whether the store marks the ICD as just created, in the main window. */
export const createdIn = (
  store: { getState: () => Session.State },
  key: icd.Key,
): boolean | undefined =>
  documentIn(store.getState()[Session.ICD.SLICE_NAME], key)?.created;

/** @returns the title of the group of the field picker that note marks. */
export const titleOf = (note: HTMLElement): string =>
  note.parentElement?.firstChild?.textContent ?? "";

/** @returns whether the field picker fades value, the name of one of its values. */
export const isDimmed = (value: HTMLElement): boolean =>
  value.closest(".console--dimmed") != null;

/** Types text into the input with label, then commits it on blur. */
export const typeText = async (
  label: RegExp,
  text: string,
): Promise<HTMLInputElement> => {
  const input = await screen.findByLabelText<HTMLInputElement>(label);
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value: text } });
  fireEvent.blur(input);
  return input;
};

/** Waits for input to refuse text, then checks that a hover shows error. */
export const expectRefused = async (
  input: HTMLInputElement,
  text: string,
  error: string,
): Promise<void> => {
  await waitFor(() => expect(input.getAttribute("aria-invalid")).toBe("true"));
  expect(input.value).toBe(text);
  await userEvent.hover(input);
  await screen.findByText(error);
};

/** @returns a client of the Owner role that can do only the given actions on ICDs. */
export const createICDClient = async (
  client: Synnax,
  actions: access.Action[],
): Promise<Synnax> => {
  const owner = (await client.access.roles.retrieve({})).find(
    ({ name }) => name === "Owner",
  );
  assertDefined(owner, "no built-in role named Owner");
  const policies = await client.access.policies.retrieve({ roles: [owner.key] });
  const isICD = ({ type }: resource.ID) => type === icd.TYPE_RESOURCE_ID.type;
  const limited = await createTestClientWithPolicy(client, [
    ...policies.map(({ objects, actions }) => ({
      name: uniqueName("policy"),
      objects: objects.filter((o) => !isICD(o)),
      actions,
    })),
    {
      name: uniqueName("policy"),
      objects: [icd.TYPE_RESOURCE_ID],
      actions,
    },
  ]);
  onTestFinished(async () => await limited.close());
  return limited;
};

/** @returns a client with the policies of the Owner role, which reads ICDs only. */
export const createICDReaderClient = async (client: Synnax): Promise<Synnax> =>
  await createICDClient(client, ["retrieve"]);

/** @returns an entry that reads each field of a new message of payload in a new ICD. */
export const createEntry = async (
  client: Synnax,
  payload: icd.Payload,
  rest: Partial<bus.ReadEntry> = {},
): Promise<bus.ReadEntry> => {
  const message: icd.Message = {
    key: uuid.create(),
    name: "Message 1",
    payload,
    replies: [],
  };
  const format = await client.icds.create({
    name: uniqueName("icd"),
    messages: [message],
  });
  const bindings = payload.fields.map(({ key }) =>
    icd.readBindingZ.parse({ field: key }),
  );
  return bus.readEntryZ.parse({
    ...rest,
    icd: format.key,
    messages: [{ message: message.key, bindings }],
  });
};

/** The first byte of a message, whose value selects the fields of createModeField. */
export const MODE = icd.binaryFieldZ.parse({ name: "mode", kind: "unsigned" });

/**
 * @returns a field in a byte of a message that also holds MODE. MODE selects it at
 * values, or each payload holds it when values is empty.
 */
export const createModeField = (
  name: string,
  byte: number,
  values: number[] = [],
  rest: Partial<icd.UnsignedBinaryField> = {},
): icd.BinaryField =>
  icd.binaryFieldZ.parse({
    name,
    kind: "unsigned",
    startBit: 8 * byte,
    ...(values.length > 0 && { multiplexor: MODE.key, multiplexValues: values }),
    ...rest,
  });

/** @returns an entry that reads fields of a new message that also holds MODE. */
export const createModeEntry = async (
  client: Synnax,
  ...fields: icd.BinaryField[]
): Promise<bus.ReadEntry> => {
  const held = [MODE, ...fields.filter((f) => f !== MODE)];
  const payload = icd.binaryPayloadZ.parse({ format: "binary", fields: held });
  const entry = await createEntry(client, payload);
  const [read] = entry.messages;
  read.bindings = read.bindings.filter(({ field }) =>
    fields.some(({ key }) => key === field),
  );
  return entry;
};

/**
 * @returns a target that sends a new message of payload in a new ICD, with each field
 * on a channel.
 */
export const createTarget = async (
  client: Synnax,
  payload: icd.Payload,
  rest: Partial<bus.WriteTarget> = {},
): Promise<bus.WriteTarget> => {
  const message: icd.Message = {
    key: uuid.create(),
    name: "Message 1",
    payload,
    replies: [],
  };
  const format = await client.icds.create({
    name: uniqueName("icd"),
    messages: [message],
  });
  const bindings = payload.fields.map(({ key }) =>
    icd.channelWriteBindingZ.parse({ type: "channel", field: key, channel: 0 }),
  );
  return bus.writeTargetZ.parse({
    ...rest,
    icd: format.key,
    message: { message: message.key, bindings },
  });
};

/** The enumeration that a field links: its name, and each entry with its words. */
export interface StoredStates {
  name: string;
  entries: { name: string; value: number; words: string[] }[];
}

/**
 * Reads the field at pointer in the message at index of the ICD, and the enumeration
 * that it links, through a new client, so the result is what the Core stored.
 * @throws if the message has no JSON field at pointer, or the field links none.
 */
export const retrieveStoredStates = async (
  icdKey: icd.Key,
  pointer: string,
  index = 0,
): Promise<StoredStates> => {
  const core = createTestClient();
  try {
    const message = (await core.icds.retrieve({ key: icdKey })).messages[index];
    const fields = message?.payload.format === "json" ? message.payload.fields : [];
    const field = fields.find((f) => f.pointer === pointer);
    if (field == null || !("states" in field) || field.states == null)
      throw new Error(`No field at ${pointer} links an enumeration`);
    const { enumeration, words } = field.states;
    const { name, entries } = await core.enumerations.retrieve({ key: enumeration });
    return {
      name,
      entries: entries.map(({ key, name: entry, value }) => ({
        name: entry,
        value,
        words: words.filter((w) => w.entry === key).map(({ text }) => text),
      })),
    };
  } finally {
    await core.close();
  }
};

/** @returns the name of the ICD of each key, in the order of keys. */
export const retrieveNames = async (
  client: Synnax,
  keys: icd.Key[],
): Promise<string[]> =>
  await Promise.all(keys.map(async (key) => (await client.icds.retrieve(key)).name));

/**
 * Holds each batch that client sends until release, as a slow link would.
 * @returns release, and the spy that holds the batches.
 */
export const holdBatches = (client: Synnax) => {
  const { promise, resolve: release } = Promise.withResolvers<void>();
  const send = client.batch.send.bind(client.batch);
  const held = vi.spyOn(client.batch, "send").mockImplementation(async (...args) => {
    await promise;
    return await send(...args);
  });
  onTestFinished(() => held.mockRestore());
  return { held, release };
};

/**
 * @returns a new ICD with one text message, whose one delimited field "level" sits at
 * position 1.
 * @param name - Prefixes the names of the message and the ICD.
 */
export const createTextFormat = async (client: Synnax, name = "line") => {
  const level = icd.textFieldZ.parse({
    name: "level",
    encoding: "delimited",
    position: 1,
  });
  const message = icd.messageZ.parse({
    name: uniqueName(name),
    payload: { format: "text", fields: [level] },
  });
  const ic = await client.icds.create({ name: uniqueName(name), messages: [message] });
  return { level, message, ic };
};
