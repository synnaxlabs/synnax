// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd, Synnax } from "@synnaxlabs/client";
import { ICD } from "@synnaxlabs/pluto";
import { type record, uuid } from "@synnaxlabs/x";

import {
  type FormatForm,
  formatOf,
  type Formats,
  removeReplies,
} from "@/platform/icd/Formats";
import { mostRead } from "@/platform/icd/read";

/**
 * @param device - The escaped name of the device.
 * @returns the start of the channel names of the entry or target with key, such as
 * `port_2`: the device and the position of the source in sources, from 1.
 */
export const sourcePrefix = (
  device: string,
  sources: record.Keyed<string>[],
  key: string,
): string => `${device}_${sources.findIndex((s) => s.key === key) + 1}`;

/** @returns a name like "Message 2" that no message in held has. */
export const numberedName = (held: icd.Message[]): string => {
  const names = new Set(held.map(({ name }) => name));
  let n = held.length + 1;
  while (names.has(`Message ${n}`)) n++;
  return `Message ${n}`;
};

/** @returns a message of payload with a name that no message in held has. */
export const createNumbered = (
  held: icd.Message[],
  payload: icd.Payload,
): icd.Message => ({
  key: uuid.create(),
  name: numberedName(held),
  payload,
  replies: [],
});

export interface AddHomeMessagesParams {
  client: Synnax;
  /** The open forms of the ICDs of the sources. */
  formats: Formats;
  /** The sources of a task. The ICD that the most of them use takes the messages. */
  sources: { icd: icd.Key }[];
  /** The name of a new ICD, for sources that use none. */
  name: string;
  /** @returns the messages to add, given the messages that the ICD holds. */
  create: (held: icd.Message[]) => icd.Message[];
}

/** @returns the name of the ICD of a task named name, or fallback for a blank name. */
export const nameOfTask = (name: string, fallback: string): string =>
  name.trim() || fallback;

export interface AddHomeMessagesResult {
  icd: icd.Key;
  /** The messages that the ICD gains, in the order that create gives them. */
  messages: icd.Message[];
}

/**
 * Adds the messages that create gives to the ICD that the most sources use, through its
 * form, or to a new ICD named name when no source uses one.
 */
export const addHomeMessages = async ({
  client,
  formats,
  sources,
  name,
  create,
}: AddHomeMessagesParams): Promise<AddHomeMessagesResult> => {
  const home = mostRead(sources);
  if (home == null) {
    const messages = create([]);
    const { key } = await client.icds.create(
      { name, messages },
      { renameIfTaken: true },
    );
    return { icd: key, messages };
  }
  const form = formatOf(formats, home);
  const held = form.value().messages;
  const messages = create(held);
  form.batch(() => {
    let after = held.at(-1)?.key;
    for (const m of messages) {
      form.insert(ICD.formPath.messages, m, after);
      after = m.key;
    }
  });
  return { icd: home, messages };
};

export interface RemoveMadeParams {
  /** The open forms of the ICDs of the sources. */
  formats: Formats;
  /** The key of each message that the task made while its form is open. */
  made: ReadonlySet<string>;
  icd: icd.Key;
  /** The message that a source of the task stops using. */
  message: icd.MessageKey;
  /** Whether another source of the task uses the message. */
  usedElsewhere: boolean;
}

/**
 * Removes a message from its ICD, through the ICD's form, when the task made it, it has
 * no fields, and no other source uses it.
 */
export const removeMade = ({
  formats,
  made,
  icd: key,
  message,
  usedElsewhere,
}: RemoveMadeParams): void => {
  if (usedElsewhere || !made.has(message)) return;
  const form = formatOf(formats, key);
  const held = form.value().messages.find((m) => m.key === message);
  if (held?.payload.fields.length === 0) removeMessage(form, message);
};

/**
 * Removes a message from an ICD, through its form, and its key from the replies of each
 * other message.
 */
export const removeMessage = (form: FormatForm, message: icd.MessageKey): void =>
  form.batch(() => {
    removeReplies(form, [message]);
    form.remove(ICD.formPath.messages[message]);
  });
